#!/usr/bin/env bash
# apiduo.cn 定时巡检与告警入口（由 cron 每 10 分钟执行，只读）。
#
# 行为：
#   1. 运行 preflight.sh（只读自检）；
#   2. FAIL，或第 7、12–15 节的风险 WARN 时告警，包括日志链路中断、spool 积压、写入器降级、
#      旧版非法 UTF-8、ClickHouse 资源、任务风险日志、5xx/P95、outbox 与维护 leader；
#   3. 告警出口（按优先级）：
#        - /etc/apiduo-cn-alert.env 里的 APIDUO_ALERT_WECOM_KEY（企业微信群机器人）
#        - /etc/apiduo-cn-alert.env 里的 APIDUO_ALERT_WEBHOOK（通用 JSON {"text": ...}）
#      都没有配置时只写本地日志与状态文件，不静默丢失。
#   4. 同一告警内容 6 小时内只推送一次；恢复后推送一次恢复通知。
#
# 安装：cp 到 /opt/apiduo-cn/alert-check.sh，crontab 增加：
#   */10 * * * * /opt/apiduo-cn/alert-check.sh >/dev/null 2>&1
# 手动验证：bash /opt/apiduo-cn/alert-check.sh && tail -5 /www/wwwlogs/apiduo-cn/preflight-alert.log
set -uo pipefail

PREFLIGHT=${PREFLIGHT:-/opt/apiduo-cn/preflight.sh}
LOG=${LOG:-/www/wwwlogs/apiduo-cn/preflight-alert.log}
STATE=${STATE:-/opt/apiduo-cn/.alert-state}
ENV_FILE=${ENV_FILE:-/etc/apiduo-cn-alert.env}
COOLDOWN_SECONDS=${COOLDOWN_SECONDS:-21600}

mkdir -p "$(dirname "$LOG")"
if [ -f "$LOG" ] && [ "$(wc -l < "$LOG" 2>/dev/null || echo 0)" -gt 5000 ]; then
    tail -n 2000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
fi

ts() { date '+%F %T'; }
log() { echo "[$(ts)] $*" >> "$LOG"; }

if [ -f "$ENV_FILE" ]; then
    # shellcheck disable=SC1090
    . "$ENV_FILE"
fi

now=$(date +%s)
if command -v flock >/dev/null; then
    exec 9>"$STATE.lock" || exit 1
    flock -n 9 || { log "WARN previous alert check still running"; exit 1; }
fi
output=$(timeout 180 bash "$PREFLIGHT" 2>&1)
rc=$?
if [ "$rc" -eq 124 ]; then output="  FAIL preflight timeout"; fi
# preflight 用 ANSI 颜色包住 OK/WARN/FAIL；不去色直接按 "WARN " 匹配会漏掉
# 真实输出（WARN 与空格之间隔着 ESC[0m）。先统一去色再解析。
plain=$(printf '%s\n' "$output" | sed -E $'s/\033\\[[0-9;]*m//g')
summary=$(printf '%s\n' "$plain" | tail -1)
fails=$(printf '%s\n' "$plain" | grep -E '^  .*FAIL ' || true)
# 第 7 节「点击日志链路」的断链/停滞 WARN 不在下方通用正则里，但属于必须告警的风险：
# 明确匹配「日志写入链路可能断了」与「spool 未确认排空，日志写入器可能停滞」，
# 避免正常低峰提示或未找到访问日志等非故障提示误触发告警。
sec7_risks=$(printf '%s\n' "$plain" | awk '
    /^== 7\. 点击日志链路 ==/ { in_s7=1; next }
    /^== [0-9]+\./ { in_s7=0 }
    in_s7 && /^  .*WARN / && ($0 ~ /日志写入链路可能断了/ || $0 ~ /日志写入器可能停滞/) { print }
')
risks=$(printf '%s\n' "$plain" | grep -Ei '^  .*WARN .*(Task billing commit unresolved|备份目录时间异常|blocked=true|log writer insert timed out|log inserter close failed|fallback connection close failed|Submission requires reconciliation|Task submission checkpoint failed|Task submission balances unconfirmed|Cannot persist pending submission|No writable log gap directory|Token audit could not be persisted|audit outbox unavailable|log writer degraded to synchronous|ClickHouse|RSS=|系统表|Code: 241|风险日志|读取应用日志失败|无法统计入口 HTTP 指标|task_submission_orphan_risk|CRITICAL Coding Plan|维护无 leader|维护 leader|入口 5xx|P95|outbox|旧版非法 UTF-8|spool 积压|待重放|log writer disabled|日志写入器|日志保留|TTL|资金缺口|隔离|审计|billing|mj_pending|log spool|log fallback|writer startup|audit .*failed|audit event may be lost|audit log write failed|log database split|refusing automatic replay|cannot verify ClickHouse log visibility|Corrupt fallback spool record isolated|Unresolved log quarantine)' || true)
if [ -n "$sec7_risks" ]; then risks="${risks:+$risks\n}$sec7_risks"; fi

alert=""
if [ "$rc" -ne 0 ] || [ -n "$fails" ]; then
    # A freshly recreated app container reports health "starting" for the
    # first healthcheck interval after a deploy; do not page for that window.
    if [ -n "$fails" ] && [ "$(printf '%s\n' "$fails" | grep -vc 'apiduo-cn 状态=running|starting' || true)" -eq 0 ]; then
        started=$(docker inspect -f '{{.State.StartedAt}}' apiduo-cn 2>/dev/null || true)
        started_at=$(date -d "$started" +%s 2>/dev/null || echo 0)
        if [ "$started_at" -gt 0 ] && [ $((now - started_at)) -lt 120 ]; then
            log "STARTING grace (${now} - ${started_at}s) $summary"
            echo "STARTING grace: $summary"
            exit 0
        fi
    fi
    alert="FAIL $(printf '%s' "${fails:-$summary}" | head -c 1200)"
elif [ -n "$risks" ]; then
    alert="WARN $(printf '%s' "$risks" | head -c 1200)"
fi

response=$(mktemp) || exit 1
trap 'rm -f "$response"' EXIT
post_alert() {
    local channel=$1 url=$2 payload=$3 status
    # webhook 可能包含凭据，配置只从 stdin 传给 curl，拒绝插入额外配置行。
    if [[ "$url" =~ [[:cntrl:]] || "$url" == *'"'* || "$url" == *'\'* ]]; then
        log "WARN $channel invalid URL"
        return 1
    fi
    status=$(printf 'url = "%s"\n' "$url" | curl -q --config - -sS -m 10 -o "$response" -w '%{http_code}' \
        -H 'Content-Type: application/json' -X POST -d "$payload" 2>/dev/null) || { log "WARN $channel transport failure"; return 1; }
    [[ "$status" =~ ^2[0-9][0-9]$ ]] || { log "WARN $channel HTTP $status"; return 1; }
    if [ "$channel" = wecom ]; then
        local code
        code=$(python3 -c 'import json, sys
code = json.load(open(sys.argv[1])).get("errcode")
print(code if type(code) is int else "invalid")' "$response" 2>/dev/null) || code=invalid
        [ "$code" = 0 ] || { log "WARN wecom errcode=$code"; return 1; }
    fi
}

send_alert() {
    local msg=$1
    local full="[apiduo-cn] $(ts) $msg"
    local payload
    if [ -z "${APIDUO_ALERT_WECOM_KEY:-}${APIDUO_ALERT_WEBHOOK:-}" ]; then
        log "local-only (no channel configured) $msg"
        return 0
    fi
    payload=$(python3 - "$full" <<'PY'
import json, sys
text = sys.argv[1][:1800]
print(json.dumps({"msgtype": "text", "text": {"content": text}}, ensure_ascii=False))
PY
) || { log "WARN alert payload encoding failed"; return 1; }
    if [ -n "${APIDUO_ALERT_WECOM_KEY:-}" ]; then
        post_alert wecom "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=$APIDUO_ALERT_WECOM_KEY" "$payload" && return 0
    fi
    if [ -n "${APIDUO_ALERT_WEBHOOK:-}" ]; then
        local text_msg
        text_msg=$(python3 - "$full" <<'PY'
import json, sys
print(json.dumps({"text": sys.argv[1][:1800]}, ensure_ascii=False))
PY
) || { log "WARN alert payload encoding failed"; return 1; }
        post_alert webhook "$APIDUO_ALERT_WEBHOOK" "$text_msg" && return 0
    fi
    return 1
}

if [ -n "$alert" ]; then
    # 去重忽略自然增长的未确认时长，通知正文仍显示实时年龄。
    hash=$(printf '%s' "$alert" | sed -E 's/最老约 [0-9]+ (秒|分钟|小时)未确认/最老约 <age> 未确认/g' | sha256sum | cut -c1-16)
    last_hash=""; last_at=0; last_state="ok"
    if [ -f "$STATE" ]; then
        # shellcheck disable=SC1090
        . "$STATE"
    fi
    if [ "$hash" = "$last_hash" ] && [ $((now - last_at)) -lt "$COOLDOWN_SECONDS" ]; then
        log "ALERT (dedup) $alert"
    else
        if send_alert "$alert"; then
            log "ALERT recorded $alert"
        else
            log "WARN ALERT delivery failed, retry next check: $alert"
            exit 1
        fi
        printf 'last_hash=%s\nlast_at=%s\nlast_state=alert\n' "$hash" "$now" > "$STATE"
    fi
    echo "$alert" | head -c 2000
    exit 1
fi

if [ -f "$STATE" ]; then
    # shellcheck disable=SC1090
    . "$STATE"
    if [ "${last_state:-ok}" = "alert" ]; then
        if ! send_alert "RECOVERED $(ts) preflight 恢复正常（$summary）"; then
            log "WARN RECOVERED delivery failed, retry next check"
            exit 1
        fi
        log "RECOVERED recorded"
        printf 'last_hash=\nlast_at=%s\nlast_state=ok\n' "$now" > "$STATE"
    fi
fi
log "OK $summary"
echo "OK $summary"
