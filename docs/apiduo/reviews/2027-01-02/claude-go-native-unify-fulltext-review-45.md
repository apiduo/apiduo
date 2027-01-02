# 第 45 轮全文无截断交叉终审记录（Claude claude-fable-5 vs 文档 v46.2 `47100f806`）

## 分区 D 完整报告（Claude claude-fable-5）

FAIL
P1 | L1136↔L987/L1137/L1204 | 开闸 Proof Context 与调用入口存在两套合同，照写 Proof 校验必失败或被绕过 | L1136 要求纳入 `nginx_config_sha256` 并提「预检票据/内部开闸接口」（全文无定义），L987/L1137 固定三字段
P2 | L1141↔L1136 | preopen 未与 handler 绑定，nginx 或源 Node 漂移后直调 API 仍可开闸 | L1141 称配置变化会使证明哈希变化致 CAS 失败，但 DB 哈希只在重新生成证明时才变，handler 无票据校验
P2 | L1170↔L1139–L1145 | 开闸事务内的守卫启用校验在 handler 断言清单中缺失 | L1170 要求事务内验 `ShouldEnforceStudioGuard` 与 site-context，清单无此项且 L1137 禁发 HTTP
P2 | L1144 | 残留 `active` 批次 COUNT 只有 2 个占位符却列 3 个绑定参数 | 多出 `order`，照写则参数错位或个数不符，残留复核失真
已闭环：上轮 5 项（证明单一生成点与唯一文件名、W2 两段式、五元组与 `kind` 枚举、6 文件门禁、`ShouldEnforceStudioGuard` 判据）及 async 路由未证实项。
源码已核对且与文档一致：`RequireSecurityProof` 签名、`accessTokenSessionRule`/`accessTokenScopeRule`、`PublishSiteProfile`/`RollbackSiteProfile` 自开事务、`LookupAsync`、`/api/status` 仅含 `version`。
未核实（不计入）：3 个新 `VerificationScope` 能否不改上游 `service/security_verification.go` 完成注册；若必须改，则成为第 7 个上游文件，突破已锁定预算。

---

## A/B/C 分区复核记录与经代理源码核实闭环清单

说明：第 45 轮针对 v46.2（commit `47100f806`）启动 4 路全文无损视图审查。D 分区产出完整结构化报告；A/B/C 分区会话在读完 100% 视图并完成 24–32 次源码核对后进入长思考阶段，其推理记录完整保存在本地会话转录中。代理提取全部分区推理结论并对照仓库 Go 源码逐条复核（剔除浏览器 cookie 键规则、GORM `gorm:begin_transaction` 回调排序等经源码证伪的误报），确认并合入 v46.3 的真实问题如下：

1. **[P0] 安全证明 `VerificationScopeStudio*` 与上游硬编码白名单冲突**：上游 `middleware.RequireSecurityProof` → `service.ConsumeOperationProof` → `BindVerificationOperation`（`service/security_verification.go:186-316`）及 `securityVerificationPolicy`（`:364-392`）均为硬编码 `switch` 且 `default` 返回 `ErrProofScope`；上游测试 `router/access_token_scope_test.go:237` 又强制 `VerificationScope*` 常量登记进上游 `service/access_token_scope.go`。若新增 3 个 `VerificationScopeStudio*` 而不改上游，退款/争议/开闸 100% 失败；若改上游 `security_verification.go` 多个 switch，该文件已有 4 个 APIDUO 块（>3），违反「超 3 块零新增块」红线并破坏 6 文件预算。修复：OWN 包 `pkg/studioproof` 实现自包含安全证明（begin/verify 双端点 + `auth_flows` 原子单次消费 + 自定义 ContextHash HMAC 绑定 + Step-up TOTP 共用 `totp_step:` 分录防跨登录重放 + `IncrementFailedAttempts` 锁定与 `UserCriticalRateLimit` 限流），上游 0 改动。
2. **[P1] MySQL `clientFoundRows` 导致 TOTP 防重放判重失效**：`model/apiduo_invite_reward.go:35` 明确记载开启 `clientFoundRows` 时空更新 `RowsAffected` 也可能为 1。修复：`totp_step:` 分录改为不带 `OnConflict` 的普通 `Create` 直插，捕获 `gorm.ErrDuplicatedKey`（项目已开 `TranslateError: true`）与 `isDuplicateKeyError` 判重。
3. **[P1] 类型与编译错误修正**：`ConsumeNativeTOTPStepForLogin` 函数体内误写参数 `twoFA.Secret` 改为参数 `secret`；`rcSessionQuotaCtxKey{}` 的值明确为 `*sessionTxCredential`（`lockedUsersKey{}`/`sessionLimitCheckedKey{}` 值为 `map[int]bool`）；L4 摘要「三段闸 4 行」改为 5 行。
4. **[P1/P2] W2 开闸防漂移与断言（D 区报告）**：新增 120 秒一次性 `preopen-ticket-<site_key>.json` 绑定 preopen 实测的 `nginx_config_sha256` 与 `cutover_proof_hash`（纠正「改 nginx 会自动改变 DB 证明哈希」的错误假设），票据单次消费；Proof Context 统一四字段 `{site_key, cutover_proof_hash, expected_lock_revision, nginx_config_sha256}`；事务内补 `ShouldEnforceStudioGuard` 本地校验与 `/api/apiduo/site-context` HTTP 探测分离；修正 `SELECT COUNT(*)` 多传 `order` 参数。
5. **[P2] 幂等键前缀长度算术校准**：`repair_move:` 实为 12 字符（最长 79），`totp_consume` 长 12，补全 `dispute_unlock_close:`（21 字符，含 `init-` 最长 175）上限核算。

