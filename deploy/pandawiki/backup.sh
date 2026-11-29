#!/usr/bin/env bash
# 备份 PandaWiki：PG 逻辑备份 + data/ 目录 + .env。
# 数据库以 pg_dump 为准；MinIO/Qdrant 是文件级快照，运行中复制属于 best effort。
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"

STAMP="$(date +%Y%m%d-%H%M)"
OUT="backup/$STAMP"
mkdir -p "$OUT"

echo "1/3 pg_dump…"
docker compose exec -T postgres pg_dump -U panda-wiki panda-wiki | gzip > "$OUT/postgres.sql.gz"

echo "2/3 data/ 打包…"
tar -czf "$OUT/data.tar.gz" data

echo "3/3 .env…"
cp .env "$OUT/env.backup"
chmod 600 "$OUT/env.backup"

echo
echo "OK  $OUT"
du -sh "$OUT"/* | sed 's/^/    /'
echo
echo "恢复要点："
echo "  - 停 compose 后解压 data.tar.gz 回当前目录，再 up -d"
echo "  - 数据库也可用：gunzip -c postgres.sql.gz | docker compose exec -T postgres psql -U panda-wiki -d panda-wiki"
echo "  - env.backup 含密钥，按密钥管理，不要提交 Git"
