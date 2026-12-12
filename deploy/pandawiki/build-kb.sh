#!/usr/bin/env bash
# 把对外 Markdown 打成 PandaWiki 可导入的 ZIP，并在打包前拦截敏感信息。
#
#   ./build-kb.sh ../../docs/public
#   ./build-kb.sh ../../docs/public /tmp/kb-out
#
# 退出码：0 成功；1 命中敏感信息/禁用文件；2 参数或环境错误。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="${1:-$ROOT/../../docs/public}"
OUT="${2:-$ROOT/dist}"

if ! command -v zip >/dev/null 2>&1; then
    echo "缺少 zip 命令" >&2
    exit 2
fi
if [ ! -d "$SRC" ]; then
    echo "源目录不存在：$SRC" >&2
    echo "用法：$0 <对外文档目录> [输出目录]" >&2
    exit 2
fi

SRC="$(cd "$SRC" && pwd)"
mkdir -p "$OUT"

files=()
while IFS= read -r f; do
    files+=("$f")
done < <(find "$SRC" -type f -name '*.md' ! -name '_*' | sort)

if [ "${#files[@]}" -eq 0 ]; then
    echo "源目录里没有可打包的 .md（_ 开头的说明文件会被跳过）：$SRC" >&2
    exit 2
fi

# 文件名黑名单：运维、升级、E2E、故障复盘不进对外知识库
NAME_BLOCK='/(ops-[^/]*|[^/]*upgrade[^/]*|[^/]*e2e[^/]*|error-analysis[^/]*)\.md$'

# 内容黑名单：IP、令牌、内部域名
PATTERN='([0-9]{1,3}\.){3}[0-9]{1,3}'
PATTERN="$PATTERN|(sk-[A-Za-z0-9_-]{8,}|nap_[A-Za-z0-9]{8,}|Bearer[[:space:]]+[A-Za-z0-9._-]{16,})"
PATTERN="$PATTERN|(1task\.cn|oss\.s3ai\.cn|ghcr\.io|127\.0\.0\.1|localhost|192\.168\.|10\.[0-9]{1,3}\.|172\.(1[6-9]|2[0-9]|3[01])\.)"

blocked=0
rels=()
for f in "${files[@]}"; do
    rel="${f#"$SRC"/}"
    rels+=("$rel")

    if printf '%s' "/$rel" | grep -qiE "$NAME_BLOCK"; then
        echo "BLOCKED 文件名命中黑名单：$rel" >&2
        blocked=1
        continue
    fi

    if hits=$(grep -nE "$PATTERN" "$f" 2>/dev/null); then
        echo "BLOCKED 敏感信息：${rel}（第 $(printf '%s\n' "$hits" | cut -d: -f1 | paste -sd, -) 行）" >&2
        echo "    只报行号、不打印内容：命中行本身可能就是密钥。" >&2
        blocked=1
    fi
done

if [ "$blocked" -ne 0 ]; then
    echo >&2
    echo "打包中止。改文档，不要加 --force。" >&2
    exit 1
fi

STAMP="$(date +%Y%m%d-%H%M)"
ZIP="$OUT/apiduo-kb-$STAMP.zip"
MANIFEST="$OUT/apiduo-kb-$STAMP.manifest.txt"

# zip 是「更新」语义：同一分钟重跑会保留上一版里已删除的成员。
# 每次从空文件开始，保证包里的文件就是这次清单里的文件。
rm -f "$ZIP"

if command -v sha256sum >/dev/null 2>&1; then
    SHA="sha256sum"
else
    SHA="shasum -a 256"
fi

(
    cd "$SRC"
    zip -q -X "$ZIP" "${rels[@]}"
)

{
    echo "# apiduo KB package"
    echo "generated: $(date '+%Y-%m-%dT%H:%M:%S%z')"
    echo "source: $SRC"
    echo "files: ${#files[@]}"
    echo
    for f in "${files[@]}"; do
        rel="${f#"$SRC"/}"
        printf '%s  %s\n' "$($SHA "$f" | awk '{print $1}')" "$rel"
    done
} > "$MANIFEST"

echo "OK  ${#files[@]} 篇"
echo "ZIP      $ZIP"
echo "MANIFEST $MANIFEST"
