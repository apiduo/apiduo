#!/usr/bin/env bash
# 用固定版本的官方 compose 起 PandaWiki，不跑闭源安装器。
# 要求：root（挂载 /run/pandawiki）、Docker 24+、compose v2、openssl、curl。
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"

need() {
    command -v "$1" >/dev/null 2>&1 || { echo "缺少命令：$1" >&2; exit 1; }
}
need docker
need openssl
need curl
docker compose version >/dev/null 2>&1 || { echo "需要 docker compose v2" >&2; exit 1; }

if [ "$(id -u)" -ne 0 ]; then
    echo "请用 root 运行：compose 会挂载 /run/pandawiki，并在当前目录创建 data/。" >&2
    exit 1
fi

if [ -f .env ]; then
    echo ".env 已存在，不覆盖。要重建请先备份并删除 .env。" >&2
    if grep -q 'CHANGE_ME' .env; then
        echo ".env 里还有 CHANGE_ME 占位值，拒绝启动。先改掉或用 deploy.sh 重新生成。" >&2
        exit 1
    fi
else
    umask 077
    gen() { openssl rand -hex 24; }
    admin_pw="$(openssl rand -base64 24 | tr -d '/+=' | cut -c1-16)"
    cat > .env <<EOF
TIMEZONE=Asia/Shanghai
SUBNET_PREFIX=169.254.15
POSTGRES_PASSWORD=$(gen)
NATS_PASSWORD=$(gen)
JWT_SECRET=$(gen)
S3_SECRET_KEY=$(gen)
QDRANT_API_KEY=$(gen)
REDIS_PASSWORD=$(gen)
ADMIN_PASSWORD=${admin_pw}
ADMIN_PORT=2443
EOF
    chmod 600 .env
    echo "已生成 .env（600）"
fi

mkdir -p /run/pandawiki data

ADMIN_PORT_VALUE="$(grep '^ADMIN_PORT=' .env | cut -d= -f2- | tr -d '[:space:]')"
ADMIN_PORT_VALUE="${ADMIN_PORT_VALUE:-2443}"
if [ "$ADMIN_PORT_VALUE" != "2443" ]; then
    echo "警告：ADMIN_PORT=${ADMIN_PORT_VALUE}，而 nginx.conf.example 的上游写的是 2443；" >&2
    echo "      反代前先把它改成同一个端口。" >&2
fi

if command -v ss >/dev/null 2>&1; then
    if ss -lntp | grep -q ":${ADMIN_PORT_VALUE} "; then
        echo "${ADMIN_PORT_VALUE} 已被占用，先停掉占用进程。" >&2
        exit 1
    fi
    if ss -lntp | grep -qE ':(80|443) '; then
        echo "警告：80/443 已被占用。compose 里 caddy 使用 host 网络，可能冲突；" >&2
        echo "      先看 README「caddy 与宿主 nginx」一节，再决定是否继续。" >&2
        read -r -p "继续？[y/N] " ans
        [ "$ans" = "y" ] || exit 1
    fi
fi

echo "拉取 12 个镜像（首次约 1–2 GB）…"
docker compose pull
docker compose up -d

echo "等待 127.0.0.1:${ADMIN_PORT_VALUE}…"
ok=0
for _ in $(seq 1 60); do
    if curl -fsS -o /dev/null "http://127.0.0.1:${ADMIN_PORT_VALUE}/"; then ok=1; break; fi
    sleep 2
done
if [ "$ok" -ne 1 ]; then
    echo "启动超时。看日志：docker compose -p panda-wiki logs --tail=120" >&2
    exit 1
fi

echo
echo "OK  http://127.0.0.1:${ADMIN_PORT_VALUE}/"
echo "admin 密码在 .env 的 ADMIN_PASSWORD（不在终端回显，避免留在日志里）"
echo
echo "注意：首页能打开不等于可用。12 个容器里只有 postgres 有健康检查，"
echo "      导入、检索、IM 回调都要按 README §7 再验一遍。"
echo
echo "下一步："
echo "  1. 按 nginx.conf.example 反代到公网域名（2443 不要直接暴露）"
echo "  2. 登录后台配模型：Base URL 指 apiduo /v1，Key 用客服专用令牌"
echo "  3. ./build-kb.sh ../../docs/public 出 ZIP，后台导入"
echo "  4. 按 acceptance.md 跑 30 条"
