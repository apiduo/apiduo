VERDICT: FIX_REQUIRED

- **中危（第 6 项）** 跨版本回归测试在修复合入 `main` 后可能假通过。测试从可移动的 `origin/main` 或 `main` 导出所谓旧版代码。如果该引用已包含修复，导出的 `settleBatch` 会在退款时直接冲正，后续测试仍能读到 `0`，即使启动补偿失效也会通过。应从当前仓库导出固定的未修复提交，并在启动新版前用旧版连接断言窗口仍占用 `300`。 [p0-billing-guards.test.mjs](/tmp/apiduo-studio-p0-fix/server/tests/p0-billing-guards.test.mjs:514)