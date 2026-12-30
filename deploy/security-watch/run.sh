#!/bin/bash
# Wrapper for apiduo-sec-watch with per-mode lock and bounded log size
MODE="${1:-audit}"
exec 9>"/tmp/apiduo-sec-watch-${MODE}.lock"
flock -n 9 || exit 0
LOG="/var/log/apiduo-sec-watch-${MODE}.log"
# Keep last 2000 lines if log > 5MB
if [ -f "$LOG" ] && [ "$(stat -c%s "$LOG" 2>/dev/null || echo 0)" -gt 5000000 ]; then
  tail -n 2000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
fi
/usr/bin/python3 /opt/apiduo-sec-watch/watch.py "$MODE" >> "$LOG" 2>&1
