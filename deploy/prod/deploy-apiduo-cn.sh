#!/usr/bin/env bash
#
# apiduo.cn 单机发版：pull → compose up → 健康检查，全程持锁。
#
# 为什么要锁：`docker compose up -d` 不是原子操作。它先 Removed 旧容器、
# 再创建新容器；两个 compose 同时跑时，第二个会撞上第一个的临时容器名
# （Conflict: /<id>_apiduo-cn already in use）。此时重试更糟：compose 会再
# Removed 一次，可能停在「旧容器已删、新容器 Created 未 Start」，站点直接没有
# 实例。2026-12-02 升 0.0.287 时实测发生过，中断约 1–2 分钟。
#
# 用法（在 /opt/apiduo-cn/ 下执行，或把本文件放过去）：
#   ./deploy-apiduo-cn.sh 0.0.287
#
set -euo pipefail

VERSION="${1:-}"
if [[ -z "$VERSION" ]]; then
  echo "usage: $(basename "$0") <version>   e.g. $(basename "$0") 0.0.287" >&2
  exit 2
fi

DIR="${APIDUO_CN_DIR:-/opt/apiduo-cn}"
COMPOSE_FILE="$DIR/docker-compose.apiduo-cn.yml"
IMAGE="ghcr.io/apiduo/apiduo:$VERSION"
LOCK="${APIDUO_CN_LOCK:-/var/lock/apiduo-cn-deploy.lock}"

exec 200>"$LOCK"
if ! flock -n 200; then
  echo "另一个部署进程正持有 $LOCK，本次不做任何改动" >&2
  exit 1
fi

# 半成品容器（Created 未 Start）是上一次部署被打断的残留。它没有价值
# （镜像版本未必是本次要的，名字还是临时名），清掉再走正常流程；持锁之后
# 这一段不会再被第二个 compose 打断。
stale="$(docker ps -a --format '{{.Names}}' | grep -E '^[0-9a-f]{12}_apiduo-cn$' || true)"
if [[ -n "$stale" ]]; then
  echo "清理上一次中断留下的半成品容器 $stale" >&2
  docker rm "$stale" >/dev/null
fi

docker pull "$IMAGE"
cd "$DIR"
# --no-deps：本机的 apiduo-cn-clickhouse 是早年 `docker run` 起的独立容器，
# 没有 compose 的 project label，compose 认为它不存在、要按 container_name
# 新建，于是每次 up 都撞 "name already in use" 并整单失败（2026-12-12 实测）。
# mysql 有 label、CH 没有，所以不能只靠 compose 的依赖收敛；起应用即可，
# 依赖是否就绪由下面的 /api/status 断言兜底（DB 连不上 success 不会为 true）。
# Redis 先起并等它就绪：--no-deps 不会自动拉起依赖，而应用启动时 Redis ping
# 失败会直接 FatalLog 退出。已在运行时此步是 no-op，不会重启 Redis。
APIDUO_IMAGE_TAG="$VERSION" docker compose -f "$COMPOSE_FILE" up -d --no-deps apiduo-cn-redis
redis_ready=0
for _ in $(seq 1 30); do
  if docker exec apiduo-cn-redis sh -c 'redis-cli -a "$REDIS_PASSWORD" --no-auth-warning ping' 2>/dev/null | grep -q PONG; then
    redis_ready=1
    break
  fi
  sleep 1
done
if [[ "$redis_ready" != "1" ]]; then
  echo "apiduo-cn-redis 30s 内未就绪，中止部署" >&2
  docker ps -a --filter name=^apiduo-cn-redis\$ --format '{{.Names}} | {{.Status}} | {{.Image}}' >&2
  exit 1
fi

APIDUO_IMAGE_TAG="$VERSION" docker compose -f "$COMPOSE_FILE" up -d --no-deps apiduo-cn

for _ in $(seq 1 30); do
  if body="$(curl -fsS --noproxy '*' -m 3 http://127.0.0.1:39047/api/status 2>/dev/null)"; then
    if grep -q '"success": *true' <<<"$body"; then
      echo "done: $(grep -o '"version": *"[^"]*"' <<<"$body" | head -1)  ($(docker ps --filter name=^apiduo-cn\$ --format '{{.Status}}'))"
      exit 0
    fi
  fi
  sleep 2
done

echo "健康检查 60s 未通过；容器状态：" >&2
docker ps -a --filter name=^apiduo-cn\$ --format '{{.Names}} | {{.Status}} | {{.Image}}' >&2
exit 1
