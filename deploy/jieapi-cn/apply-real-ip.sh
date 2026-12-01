#!/bin/bash
# 源站真实 IP 还原（jieapi.cn / core-4）
#
# 场景：入站前面挂了七层反代（2026-12-01 起为 64.81.112.31，东京）。
# 源站不做 real_ip 还原时，nginx 的 $remote_addr 恒为反代地址，apiduo 的
# c.ClientIP() 随之塌缩，令牌 allow_ips 与按 IP 的限流一起失真：
#   白名单没写反代 IP → 客户全员 403；写了 → 所有客户共享同一个"IP"。
#
# 用法：
#   ssh jump "ssh core-4 bash -s -- 64.81.112.31" < apply-real-ip.sh
#   或在源站：bash apply-real-ip.sh 64.81.112.31
#
# 幂等：已存在则跳过插入，只做 reload 与验证。
# 判据：reload 后访问日志的 $remote_addr 应恢复成长尾分布；若仍是反代 IP，
#       说明边缘回源没带 X-Forwarded-For（四层转发或代理侧未设头），
#       real_ip 无从还原，需改边缘或启用 PROXY protocol。
set -euo pipefail

EDGE="${1:?usage: $0 <edge-ip>}"
CONF="${CONF:-/www/server/panel/vhost/nginx/jieapi.cn.conf}"
LOG="${LOG:-/www/wwwlogs/jieapi.cn.log}"

[ -f "$CONF" ] || { echo "找不到 $CONF" >&2; exit 1; }
nginx -T >/dev/null 2>&1 || { echo "nginx 当前配置无法加载，先修好再执行" >&2; exit 1; }

BACKUP="$CONF.bak-$(date +%Y%m%d-%H%M%S)"
cp -a "$CONF" "$BACKUP"
echo "已备份：$BACKUP"

python3 - "$CONF" "$EDGE" <<'PY'
import sys

path, edge = sys.argv[1], sys.argv[2]
src = open(path).read()
anchor = "    server_name jieapi.cn;\n"
block = (
    f"    set_real_ip_from {edge};\n"
    "    real_ip_header X-Forwarded-For;\n"
    "    real_ip_recursive on;\n"
)

if f"set_real_ip_from {edge};" in src:
    print(f"已存在 set_real_ip_from {edge};，跳过插入")
elif anchor not in src:
    print("找不到锚点 server_name jieapi.cn;，未改动", file=sys.stderr)
    sys.exit(2)
else:
    with open(path, "w") as f:
        f.write(src.replace(anchor, anchor + block, 1))
    print(f"已插入 {edge} 的 real_ip 信任（仅该 server 块）")
PY

nginx -t
nginx -s reload

sleep 3
echo "--- reload 后最后 10 条来源 ---"
grep -F "$(date +%d/%b/%Y)" "$LOG" | tail -10 | awk '{print $1}'
echo "--- 若上面仍是 $EDGE，说明边缘回源未带 X-Forwarded-For ---"
