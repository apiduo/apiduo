NO-GO

| 核查项 | 裁决 | 依据 |
|---|---|---|
| §12 会话事务三态 | 通过 | L1155 与 L168、L172 一致。未进入闭包或闭包失败时原样返回，重试条件及例外齐全，提交结果不确定时禁止重试、回填和发布。 |
| §13 R3 撤销目标 | 通过 | L1182 与 L139 一致。预检通过后先设 `no-store`，mismatch 直接返回 401。Bearer 未获接受时，先删除 `Authorization` 再进入 Cookie 分支。 |
| SQLite WAL 补齐与探针 | 通过 | L170 覆盖两种 WAL 写法、缺省补齐及建池后实查。L204 保留 A 零读写时 B 必须收到 `SQLITE_BUSY` 的判别条件。 |
| SQLite `IMMEDIATE` 保证 | **P2** | L170、L204、L1172 漏掉驱动的提前返回。`glebarez/go-sqlite@v1.21.2` 的 `sqlite.go:893–902` 在 `_time_format` 合法且非空时，设置时间格式后直接返回，跳过 `_txlock`。该 DSN 可通过 WAL 实查，却仍以延迟事务开启。 |
| WAL 启动顺序与验收合同 | **P2** | L170 要求先查 WAL，但 L188、L199、L225 的启动合同仍从落库或扫描开始，且 L188 明确覆盖所有方言。L203 仍要求原样保留全部 `_pragma` 值，与 L170 规范化旧 `journal_mode` 项的要求冲突。 |

**可直接替换的文字**

1. **L170 步骤③开头**：“先检查 `q.Get("_time_format")`。非空时返回配置错误并拒绝启动，因为当前 SQLite 驱动会提前返回并跳过 `_txlock`。随后规范化 `_txlock`。” **L203** 增补：“SQLite DSN 带非空 `_time_format` 时必须在建池前被拒绝。”
2. **L188、L199、L225 启动顺序**：“`StartLogWriter` 首行进入 `initSessionAndPolicyStartupOnce`。在 `sync.Once` 内，先仅对 SQLite 主库查询 `PRAGMA journal_mode`，查询失败或结果转小写后不等于 `wal` 时立即调用 `common.FatalLog`。随后依次完成三键落库与规范化、存量键扫描、守卫注册及运行态刷新。”
3. **L203 的 pragma 断言**：“用 `url.ParseQuery` 解码后断言 `_txlock` 恰为一条 `immediate`，`journal_mode` 恰为一条 `journal_mode(WAL)`，其余 `_pragma` 值及相对顺序保持不变。覆盖两种 WAL 写法、缺省补齐以及显式非 WAL 拒启。”

已核对候选 `8f6e4a84e`。本轮为只读设计终审，未修改文件或运行三库验收。
