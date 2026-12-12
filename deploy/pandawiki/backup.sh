#!/usr/bin/env bash
# 备份 PandaWiki：PG 逻辑备份 + data/ 目录 + .env。
# 只有 PG 是一致的（pg_dump）；MinIO/Qdrant/NATS/Redis/RagLite 是运行中的文件拷贝（best effort）。
set -euo pipefail
umask 077
cd "$(dirname "${BASH_SOURCE[0]}")"

STAMP="$(date +%Y%m%d-%H%M)"
OUT="backup/$STAMP"
TMP="backup/.tmp-$STAMP-$$"

if [ -e "$OUT" ]; then
    echo "backup/$STAMP 已存在（同一分钟内重复执行）。" >&2
    echo "为免覆盖上一份成功备份，请等一分钟再跑，或手工改名。" >&2
    exit 1
fi

# 先写临时目录，三件套齐全后再原子改名：失败不会留下半份，也不会动到上一份。
mkdir -p "$TMP"
chmod 700 "$TMP"
trap 'rm -rf "$TMP"' EXIT

echo "1/3 pg_dump…"
if ! docker compose exec -T postgres pg_dump -U panda-wiki panda-wiki | gzip > "$TMP/postgres.sql.gz"; then
    echo "pg_dump 失败，未生成备份。" >&2
    exit 1
fi
if ! gzip -t "$TMP/postgres.sql.gz" 2>/dev/null; then
    echo "pg_dump 产物不是合法 gzip，判定失败。" >&2
    exit 1
fi
if [ "$(gzip -dc "$TMP/postgres.sql.gz" | wc -c)" -lt 1024 ]; then
    echo "pg_dump 产物过小（<1KB），判定失败。" >&2
    exit 1
fi

echo "2/3 data/ 打包…"
tar -czf "$TMP/data.tar.gz" data

echo "3/3 .env…"
cp .env "$TMP/env.backup"
chmod 600 "$TMP/env.backup"

mv "$TMP" "$OUT"
trap - EXIT

echo
echo "OK  $OUT"
du -sh "$OUT"/* | sed 's/^/    /'
echo
echo "恢复要点（顺序不能反）："
echo "  1) 先还原同版本 compose，把 env.backup 还原成 .env；否则数据库密码对不上"
echo "  2) 只起 postgres：docker compose up -d postgres"
echo "  3) 逻辑恢复：gunzip -c postgres.sql.gz | docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U panda-wiki -d panda-wiki"
echo "  4) 解压 data.tar.gz 时排除 PG 目录：tar -xzf data.tar.gz --exclude='data/postgres'"
echo "  5) 最后 docker compose up -d；向量异常就重新导入知识库 ZIP 重建，不要手工修 qdrant 文件"
echo "  6) env.backup 含密钥，按密钥管理，不要提交 Git"
