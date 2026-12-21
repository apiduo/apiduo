#!/usr/bin/env bash
# apiduo.cn 定时巡检与告警入口（由 cron 每 10 分钟执行，只读）。
#
# 行为：
#   1. 运行 preflight.sh（只读自检）；
#   2. FAIL，或第 7、12–15 节的风险 WARN 时告警，包括 spool 积压、写入器降级、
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
output=$(bash "$PREFLIGHT" 2>&1)
rc=$?
# preflight 用 ANSI 颜色包住 OK/WARN/FAIL；不去色直接按 "WARN " 匹配会漏掉
# 真实输出（WARN 与空格之间隔着 ESC[0m）。先统一去色再解析。
plain=$(printf '%s\n' "$output" | sed -E $'s/\033\\[[0-9;]*m//g')
summary=$(printf '%s\n' "$plain" | tail -1)
fails=$(printf '%s\n' "$plain" | grep -E '^  .*FAIL ' || true)
risks=$(printf '%s\n' "$plain" | grep -E '^  .*WARN .*(ClickHouse|RSS=|系统表|Code: 241|风险日志|读取应用日志失败|无法统计入口 HTTP 指标|task_submission_orphan_risk|CRITICAL Coding Plan|维护无 leader|维护 leader|入口 5xx|P95|outbox|旧版非法 UTF-8|spool 积压|待重放|log writer disabled|日志写入器)' || true)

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

send_alert() {
    local msg=$1
    local full="[apiduo-cn] $(ts) $msg"
    local payload
    payload=$(python3 - "$full" <<'PY'
import json, sys
text = sys.argv[1][:1800]
print(json.dumps({"msgtype": "text", "text": {"content": text}}, ensure_ascii=False))
PY
)
    if [ -n "${APIDUO_ALERT_WECOM_KEY:-}" ]; then
        curl -sS -m 10 -X POST \
            "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=${APIDUO_ALERT_WECOM_KEY}" \
            -H 'Content-Type: application/json' -d "$payload" >/dev/null 2>&1 \
            && return 0
        log "WARN wecom push failed"
    fi
    if [ -n "${APIDUO_ALERT_WEBHOOK:-}" ]; then
        local text_msg
        text_msg=$(python3 - "$full" <<'PY'
import json, sys
print(json.dumps({"text": sys.argv[1][:1800]}, ensure_ascii=False))
PY
)
        curl -sS -m 10 -X POST "$APIDUO_ALERT_WEBHOOK" \
            -H 'Content-Type: application/json' -d "$text_msg" >/dev/null 2>&1 \
            && return 0
        log "WARN webhook push failed"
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
            log "ALERT sent $alert"
        else
            log "ALERT local-only (no channel configured) $alert"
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
        send_alert "RECOVERED $(ts) preflight 恢复正常（$summary）" || true
        log "RECOVERED sent"
        printf 'last_hash=\nlast_at=%s\nlast_state=ok\n' "$now" > "$STATE"
    fi
fi
log "OK $summary"
echo "OK $summary"
