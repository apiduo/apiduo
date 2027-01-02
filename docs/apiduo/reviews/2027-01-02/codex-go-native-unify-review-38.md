NO-GO

| 核查项 | 裁决 | 依据 |
|---|---|---|
| SQLite WAL 查询与错误检查 | 通过 | `DB.DB()` 成功后才从 `*sql.DB` 调用 `QueryRowContext(...).Scan(&mode)`。`scanErr` 已显式检查，查询失败、无结果行、扫描失败或模式非 `wal` 均触发 `common.FatalLog`。MySQL、PostgreSQL 跳过此步。[L188](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:188) |
| §13 会话事务清单 | 通过 | 已同步为先实查 SQLite WAL，再落库、扫描、注册守卫和刷新缓存，任一步失败均调用 `common.FatalLog`。[L1172](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:1172) |
| §13 密码策略清单 | **P2 · 跨节合同冲突** | 上一轮实际指出的是相邻的 L1171。该行仍从三行落库写起，并明确规定「失败 panic 拒启动」，与正文及更新后的 L1172 冲突。`git diff` 确认 v39 改的是 L1172。[第 37 轮原文](/tmp/apiduo-unify-arch/docs/apiduo/reviews/2027-01-02/codex-go-native-unify-review-37.md) · [L1171](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:1171) |

**L1171 单行替换**（替换「三行由」至「（失败 panic 拒启动）」）：`StartLogWriter` 首行调用 `initSessionAndPolicyStartupOnce()`，在 `sync.Once` 内仅对 SQLite 主库先实查 WAL，再依次完成三行幂等落库与规范化、存量键扫描、全部守卫注册和运行态缓存刷新，任一步失败均调用 `common.FatalLog` 退出。

v39（`7a7ef28a0`）仍有这一项 P2。本轮为只读设计复核，三库运行验收未执行。
