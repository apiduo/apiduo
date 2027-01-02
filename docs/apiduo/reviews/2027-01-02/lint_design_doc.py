#!/usr/bin/env python3
"""设计文档物理单源与语法级一致性 linter（无 LLM 判断，3 秒内扫完全文）"""
import re
import sys
from pathlib import Path

p = Path(sys.argv[1] if len(sys.argv) > 1 else "/tmp/apiduo-unify-claude/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md")
t = p.read_text()
L = t.split("\n")
errors = []

# 1. Backtick parity outside fenced code blocks
in_f = False
for i, l in enumerate(L, 1):
    if l.strip().startswith("```"):
        in_f = not in_f
        continue
    if not in_f and l.count("`") % 2 == 1:
        errors.append(f"L{i} odd backticks")
if in_f:
    errors.append("unclosed code fence at EOF")

# 2. Markdown table unescaped pipe count consistency
in_t, exp = False, None
for i, l in enumerate(L, 1):
    if l.startswith("|"):
        n = len(re.findall(r"(?<!\\)\|", l))
        if not in_t:
            in_t, exp = True, n
        elif n != exp:
            errors.append(f"L{i} table column pipes {n} != expected {exp}")
    else:
        in_t, exp = False, None

# 3. Malformed patch concatenation artifacts & deprecated tokens
FORBIDDEN = [
    "****", "调用 **（", "**（调用前先构造", "直接调用 （",
    "ConsumeNativeTOTPStepForLogin", "ComputeDisputeTargets", "computeDisputeTargets",
    "excessUncoveredFen", "recovered_value_fen", "basisRemainQty", "refundUsedQty", "已获补偿累计R",
    "takeover_proof_hash", "restart=yes", "父域 hint 过期指令只在非主域", "`Clauses(clause.OnConflict{DoNothing: true})` 执行 `Create` 插入一条零 delta 纯审计记录", "`Domain=apiduo.cn` 的 `new_api_has_session`", "同名项归零", "asciiKey(48) NULL", "asciiKey(64) NULL", "asciiKey(128) NULL", "asciiKey(150) NULL", "remainingQtyAfter", "额外再加发 `Domain=apiduo.cn", "自带父域 Cookie 清理中间件", "自有父域 Cookie 清理中间件", "可选清理 `.env` 中冗余的 `SESSION_COOKIE_DOMAIN`",
    '并启用父域旧 Cookie 过期清理',
    '只对非受控精确键名调用它',
    '包含本函数与后续 `CreateStudioPasswordSession` 的整个会话签发事务',
    '192.0.0.7` 放行',
    '`192.0.0.1`（`/29` 内）',
    'IANA 官方 CSV `Global=True`）',
    '不碰 `last_used_at`）——保证用户',
    'SESSION_COOKIE_AMBIGUOUS',
    '并启用父域旧 Cookie 过期清理',
    '只对非受控精确键名调用它',
    '192.0.0.7` 放行',
    '包含本函数与后续 `CreateStudioPasswordSession` 的整个会话签发事务',
    '`SELECT key, value FROM options WHERE key IN',
    '`SELECT key FROM options WHERE',
    '.Where("key IN ?',
    '同名值 ≥2 个时先执行',
    '且 R2/R3 同名 `new_api_refresh` ≥2 个时启用',
    '不触发本函数、零额外 DB 查询',
    '`SELECT key FROM options WHERE',
    '同名值 ≥2 个时先执行',
    '且 R2/R3 同名 `new_api_refresh` ≥2 个时启用',
    '不触发本函数、零额外 DB 查询',
    '`Header().Set("Cookie"',
    '只调用 `/api/apiduo/studio/auth/*`（`password-login`',
    'APIDUO_HOST_ONLY_REVOKE_LEGACY_SESSIONS',
    '`deriveNext` 推导改写，又会绕开',
    '秘密链恢复',
    '不受 30s 宽限期限制，代数恒等',
    '代数恒等证明',
    '推导恢复器',
]
for f in FORBIDDEN:
    for i, l in enumerate(L, 1):
        if f in l and (f != "VerificationScope" or True):
            # Ignore explicit test assertions checking absence? None in doc text.
            errors.append(f"L{i} forbidden stale/malformed token {f!r}")

# 4. DDL table.column existence for all studio_* tables
tables = {}
cur = None
i_start = next(i for i, l in enumerate(L) if l.startswith('### 4.2 '))
i_end = next(i for i in range(i_start + 1, len(L)) if L[i].startswith('### 4.3 '))
for i in range(i_start, i_end):
    m = re.match(r'\d+\.\s+\*\*`(studio_[a-z_]+)`\*\*', L[i])
    if m:
        cur = m.group(1)
        tables[cur] = set()
    if cur:
        for cm in re.finditer(r'`([a-z][a-z0-9_]*)`\s+(?:asciiKey|asciiKeyCollate|NullASCIIKey|bigint|int|text|mediumtext|varchar|bool|float)', L[i]):
            tables[cur].add(cm.group(1))
for i, l in enumerate(L, 1):
    for m in re.finditer(r'`(studio_[a-z_]+)\.([a-z][a-z0-9_]*)`', l):
        if m.group(1) not in tables or m.group(2) not in tables[m.group(1)]:
            errors.append(f"L{i} undefined DDL reference {m.group(1)}.{m.group(2)}")

# 5. Prefix string length arithmetic verification
for i, l in enumerate(L, 1):
    for m in re.finditer(r"前缀 `'([A-Za-z0-9_:]+:)'` 长 (\d+)", l):
        if len(m.group(1)) != int(m.group(2)):
            errors.append(f"L{i} prefix '{m.group(1)}' real length {len(m.group(1))} != stated {m.group(2)}")

# 6. CloseOpenDisputeTx 7-arg call check (no bare undefined `result`)
for i, l in enumerate(L, 1):
    for m in re.finditer(r'closeOpenDisputeTx\(tx, [^`\n]+', l):
        parts = m.group(0).split(", ")
        if len(parts) == 7 and parts[5].strip() == "result":
            errors.append(f"L{i} closeOpenDisputeTx passes bare undefined result arg: {m.group(0)}")

if errors:
    print(f"FAILED with {len(errors)} errors:")
    for e in errors[:50]:
        print("  -", e)
    sys.exit(1)
print(f"PASS: {p.name} passed all mechanical lint checks ({len(L)} lines).")
