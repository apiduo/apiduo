NO-GO

| 核查项 | 裁决 | 依据 |
|---|---|---|
| `_time_format` 建池前拒绝 | 通过 | 驱动 `sqlite.go:893–908` 确认非空合法值会提前返回，跳过 `_txlock`。[L170](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:170) 的拒启规则与 [L203](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:203) 的测试一致，也覆盖两种 WAL 写法、规范化后唯一性和其余 `_pragma` 的相对顺序。 |
| WAL 查询调用 | **P2 · 编译** | [L188](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:188) 指定用 `DB` 执行 `QueryRowContext`。仓库的 [`model.DB`](/tmp/apiduo-unify-arch/model/main.go:69) 是 `*gorm.DB`，该类型没有此方法，按正文直接实现会编译失败。 |
| Bootstrap 顺序与摘要 | **P2 · 跨节合同** | L188、L199、L225、§10.3 L1124、§12 L1155 与 §13 L1172 对 SQLite 先查 WAL 的顺序一致。[§13 L1171](/tmp/apiduo-unify-arch/docs/apiduo/go-native-unified-sites-architecture-2027-01-02.md:1171) 仍从三行落库写起，并规定失败 `panic`，与正文的先查 WAL、失败 `FatalLog` 冲突。 |

**可直接替换文字**

1. **L188 步骤①**「仅当主库为 SQLite 时，先用 `sqlDB, err := DB.DB()` 取得主库的 `*sql.DB`，再调用 `sqlDB.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode)`。取得句柄或查询失败，或 `strings.ToLower(strings.TrimSpace(mode)) != "wal"`，立即调用 `common.FatalLog` 退出。MySQL 和 PostgreSQL 跳过本步。」
2. **L1171 首句至 `PasswordLoginEnabled` 前**「`StartLogWriter` 首行调用 `initSessionAndPolicyStartupOnce()`，在 `sync.Once` 内仅对 SQLite 主库先实查 WAL，再依次完成三行幂等落库与规范化、存量键扫描、全部守卫注册和运行态缓存刷新。任一步失败即调用 `common.FatalLog` 退出。」

已只读核对候选 `ea5f75161`、第 36 轮归档及锁定版本的驱动源码。本轮裁决限于设计审查，三库运行验收尚未执行。
