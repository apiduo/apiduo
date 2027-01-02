# 第 44 轮全文无截断交叉终审报告（Claude claude-fable-5 异构模型族 vs 文档 v45 `053003b8a`）

说明：第 44 轮首次引入非 GPT 模型族的 Claude 独立网关额度执行全文无截断审查。A/B/C/D 四分区均完成无损视图 100% 阅读与源码核对；其中 B、C、D 直接产出完整报告，A 拆分为 A1（L1–L160）与 A2（L161–L307）由完整阅读会话输出缺陷清单，全部条目经代理对照仓库源码逐条核实后合入 v46。

## 分区 B 报告

FAIL

分区 B 的 551 视图行已全部读完，下列结论均对照过 Go 源码与 Gin v1.9.1、otp v1.5.0 源码。

**[P1] L322 | 原生 TOTP 消费键可被首尾空白绕过，跨入口防重放失效**
- 证据：
  - `service/security_verification.go:674` 的 `VerifyTwoFactorCode` 先 `strings.TrimSpace(code)` 再判数字，所以 `"123456\n"`、`"\t123456"` 按 TOTP 校验通过。
  - `controller/login_verification.go:34` 把 `request.Code` 原样传入，5 行块传给 `ConsumeNativeTOTPStepForLogin` 的也是未修剪的 `code`。
  - `common/totp.go:129` 的 `ValidateNumericCode` 只去 U+0020，带 `\n` 或 `\t` 时长度为 7 报错，命中文档「非数字即 `return nil`」的备用码豁免，不写 `totp_step:` 键。
  - 结果：已在工作台或原生消费过的码，加一个换行即可在原生入口重放。
- 替换文字（替换 L322 合同 ①②）：「① 入口归一化与分类，与上游 `VerifyTwoFactorCode` 同构：第一行 `code = strings.TrimSpace(code)`；随后 `numeric, numErr := common.ValidateNumericCode(code)`。`numErr != nil` 时，仅当 `common.ValidateBackupCode(code)` 为 true 才 `return nil`（备用码豁免），否则 `return ErrTwoFACodeInvalid`。② `numErr == nil` 时，求步与 `hotp.ValidateCustom` 一律使用 `numeric`，不再使用原始 `code`。验收新增：对 `"123456\n"`、`"\t123456"`、`" 123 456 "` 三种输入，原生登录成功必写 `totp_step:` 键；同码以任意空白变体在任一入口二次提交必被拒。」

**[P2] L342、L344、L356 | 文档承诺的「斜杠变体 404」对静态路由物理不可达，实际返回 301/307**
- 证据：
  - `gin.go:617–626`：`value.handlers == nil && value.tsr && RedirectTrailingSlash` 时直接 `redirectTrailingSlash(c); return`，不进任何中间件，也不进 `NoRoute` 链。
  - `value.handlers != nil` 时路径已与注册模板逐字节匹配，「`URL.Path` 与 `c.FullPath()` 斜杠不一致」只在通配段路由上可能成立。
  - 因此在启用灰度的 Host 上，`PUT /api/option`、`POST /api/user/login/`、`POST /api/apiduo/studio/auth/password-login/` 得到的是 307，不是 404。
  - 无安全绕过（跳转后的规范路径会重新过全部守卫），但与 L342「handler 前 404」、L356「含尾斜杠不匹配一律 404」矛盾，按文写的验收必失败。
- 替换文字：「对启用灰度的 Host，存在 tsr 候选的斜杠变体由 Gin 在任何中间件之前返回同源相对 `301/307`，本方案不拦截也无法拦截；安全性由跳转后的规范路径请求重新完整经过 `ApiduoSiteHostGuard` 与全部后续守卫保证。守卫的 404 只覆盖两类：(a) `c.FullPath()==""` 且无 tsr 候选的未注册路径上的非 `GET`/`HEAD` 请求；(b) 通配段路由上 `URL.Path` 与 `c.FullPath()` 尾斜杠形态不一致。第 2 步黑名单的『含尾斜杠变体一律 404』改为『规范路径一律 404；其 tsr 变体先得 301/307，跟随后得 404』。验收断言改为：tsr 变体返回 301/307 且 `Location` 为同源相对路径，跟随后结果与规范路径一致。若必须直接 404，只能回到外层 `http.Handler`，与 `main.go` 0 diff 承诺冲突，需二选一并全文统一。」

**[P2] L460–L461、L468 | 上一轮第 8 条未闭环：暂存文件在占位行提交前无清理入口**
- 证据：步骤 ① 先下载到 `.staging/...tmp`，步骤 ② 才提交占位行。崩溃或 `tx0` 因 fence 变化回滚后文件留存，而 L468 清理器只从 `studio_assets` 行出发，永远扫不到。
- 替换文字：「步骤 ① 与 ② 对调：先生成 `asset_uuid`，在短事务 `tx0` 提交绑定当前 batch 与 `owner_fence_token` 的 `quarantined` 占位行，再下载写入 `.staging/<job_id>/<batch_id>/<asset_uuid>.tmp`；暂存路径与最终路径均由该行 UUID 派生。清理器在同一 batch 行锁下按既有三条件同时回收该 UUID 的暂存文件与最终文件，文件不存在按幂等成功处理。」

**上一轮问题在本分区的闭环情况**
- 已闭环：第 2 条（TOTP 唯一键，另有上面的 P1）、第 3 条（`studio_orders` 列与索引齐全）、第 4 条（`voucherUID` 单源）、第 6 条（IPv6 三段已独立列入）。
- 仍开放：第 5 条（即上面的 tsr P2）、第 8 条。
- 第 9 条：L392 的 `settle_seq` 口径已一致；L626–L627 的修复收口正文不在本分区，未核对。
- 第 1、7 条的行号不在本分区。

**未核实、不计入结论的三点**
- L347：`StudioRouteHostScopeGuard` 对非 studio Host 返回 503/404，而 `pay/notify` 的豁免只有文字例外。需确认 §7.3-B 把回调注册在 `studioGroup` 之外，或守卫首行按精确 `(method, path)` 放行，否则主站回调不可达。
- L342：`router.Use` 只对其后注册的路由生效。我没读 `router/main.go`，未确认 `SetApiRouter` 先于 relay、dashboard、web 路由注册。
- L370：同段「纯插入 4 行」与「新增 5 行」自相矛盾，L308/L338 写的是 +4。

**其余已核对无问题**
- 重放公式逐行代入 7 种变动分录成立。
- 索引字节核算成立。
- 全局锁序 1–6 层与各事务一致，`registerLedgerRepairTx` 无逆序。
- `[curStep, +1, −1]` 遍历顺序与 otp v1.5.0 一致。
- `auth.go` 第 620 行块的插入点存在。

未修改任何文件，未运行构建或测试。

---

## 分区 C 报告

FAIL

**P1**

1. `[P1] L836、L837（关联 L797、L884、L859）| 领取执行权时不复核 open 争议与现金上限，在途退款可与拒付叠加出款` | L884 允许在 `refund_pending` 期间登记争议，L797 的净流出核对只在事务 A 做，L836 ①–③ 与 L837 均无 `dispute_status` 检查。100 分订单锁定 100 分退款后登记渠道已划扣的拒付，仍可领取再付 100 分，C-5 还会写成 `closed_refunded`。上一轮 P0-1 未完全闭环。| 替换：L836 ② 后增加「②-bis 订单锁内要求 `dispute_status != 'open'`，否则 409 `DISPUTE_OPEN`，保持 `refund_pending` 与 V 不动，可取消或待争议关闭后再领取；并用 C-2 步骤 3 同一函数重算 `remainingRefundableFen`（排除本操作自身），要求 `refund_amount_fen <= remainingRefundableFen`，否则 409 `CASH_OUTFLOW_RECONCILIATION_REQUIRED`」。L837 `channel` 领取事务执行同样两项。C-5 现金抵扣只适用于争议登记时已处于 `refunding` 的操作。

2. `[P1] L824、L826③、L828（关联 L823、L825、L857）| qNew 有两个定义，按其中一个实现会超退` | L823 与 L824 前半定义 `qNew = Σv_i = Qlock`；L824 后半、L826 ③、L828 写「`qNew`（即二分得 `qCap`）」「记 `qNew = qCap`」。100 分 3 单位、用户已用 2、授权 100 分时 `qCap=3`、`Qlock=1`，把 `qCap` 代入 L823「唯一公式」得退 100 分只核销 1 单位，且 `qConfirmed` 记成 3。| 替换：三处统一为「`qNew := Qlock = Σv_i`（实际锁定量，可小于 `qCap`）；`actual_refund_fen = F(qConfirmed+Qlock) - F(qConfirmed)`；门槛 `Qlock > 0`；仅 `proportional` 持久化 `locked_total_qty = Qlock`」。L825 删去「同时把实际锁定数量记入 `locked_total_qty`…供成功归档使用」，改「只写 `locked_qty_by_unit`」。L857 改「`locked_total_qty` 仅 `proportional` 写入（=Σlocked），`full_compensated` 写 `locked_qty_by_unit`」。

3. `[P1] L839、L845、L846、L848、L849、L852、L836 恢复器 | 机构与渠道的网络查单被规定在订单锁和闭包 grants 锁内执行` | L839 与 L852 明文要求锁齐后「于本函数开头」调用 `VerifyTransferSuccess` 或渠道官方查单，L836 写「在订单锁内…先查」。SQLite `BEGIN IMMEDIATE` 下等于全库写锁跨一次外部 HTTP；MySQL/PG 下长时间持有闭包 grants 行锁。§5.3 L622 自己的原则是「先在事务外核查外部证据」。| 替换：「证据门槛分两段。① 事务外不持任何行锁，读订单冻结字段构造 `opCtx`，调用适配器或渠道查单得到 `receipt`。② 开事务按锁序锁齐后，`terminateActiveRefundTx` 只做内存复核：`active_refund_op_id == opID`、`refund_send_token` 摘要与取证时一致、冻结字段与 `receipt` 逐项相等，任一不符回滚并重新取证。事务内严禁任何网络调用。」L836 恢复器改为「锁外查单或补送，锁内只做 CAS 状态推进」。

**P2**

4. `[P2] L797 对 L826；L901 对 L878 | 赠送批次隔离口径仍有两套` | L797 用全部 `sku_snapshot_json.grants` 判单量纲，L826 规定只看 `PaidRefundCandidates`；L901 要求权重键集等于全部 `qty>0` 量纲，L878 规定只对应付费批次。带异量纲赠品的 SKU 按不同节实现，一边 400 一边放行。上一轮 P1-7 残留。| 替换：L797「`proportional` 要求冻结 `sku_snapshot_json.grants` 中 `has_refund_value=true` 的付费批次仅含单一 `unit_code`，赠送批次不参与判定」。L901「键集合精确等于冻结 `snapshotGrants` 中 `has_refund_value=true` 且按量纲聚合 `qty>0` 的量纲集合」。

5. `[P2] L836①、L845、L849 对 L833 | 「enabled / 已启用」未落到 accept_new 与 verify_enabled 的拆分上` | L833 规定在途操作只看 `verify_enabled`。L845 与 L849 仍写「对应已启用的 Verifier 存在」，若实现成 `accept_new`，机构停接新单后已出款操作无法确认，V 永久占用。上一轮 P1-5 残留。| 替换：L836 ①「已注册且 `accept_new == true`」。L845 与 L849「按冻结 `verifier_version` 加载且 `verify_enabled == true` 的适配器（不检查 `accept_new`）」。

6. `[P2] L742 对 L703 | pay/notify 的 PAT 规则声明位置矛盾，按 L742 实现会改第 7 个上游文件` | L703 规定 PAT 规则全部在自有 `middleware/apiduo_studio_routes.go` 的 `init()` 声明。L742 要求写进 `access_token_routes.go`，该文件首行即 `APIDUO:legacy-unmarked:BEGIN`（已 grep），不在已锁定的 6 文件预算内。| 替换 L742 括号内文字：「同时在自有 `middleware/apiduo_studio_routes.go` `init()` 为 `GET` 与 `POST /api/apiduo/studio/pay/notify` 声明 `accessTokenSessionRule`，不修改上游 `access_token_routes.go`」。

7. `[P2] L656–L657 | 三段授权闸的落点与预算、调用点对不上` | 源码中 `authenticateCodingPlanToken` 函数体在 `auth.go:727` 块，调用点有 519（`TokenAuthReadOnly`）、620、631（`mj-api-secret` 头）三处。已锁定预算只有 620 块 +4 行：闸放在 620 调用点则 519 与 631 绕过；放在函数体内则 727 块增行未计入预算。预算表不在本分区，我未读到其原文。| 替换 L657 括号：「三段闸实现在自有 `middleware/apiduo_site_api_key_gate.go` 的 `enforceSiteAPIKeyGate(c, token) bool`，由 `authenticateCodingPlanToken` 在 `GetCodingPlanTokenByHash` 成功后第一句调用（位于第 727 行 `APIDUO:coding-plan-auth` 块内，覆盖 519、620、631 三个调用点）；该块新增行数计入 markercheck 预算并重测」。

8. `[P2] L837 | channel 过最大重试窗口后查无单，没有任何终态出口` | 窗口内补送，窗口外既不补送，L848 又要求「渠道无单 → 409」，V 与 `refunding` 永久挂起。L836 的封禁证明出口只写给 offline 机构。上一轮 P1-4 残留。| 替换：「查无单时不设补送截止，持续用同一 `locked_request_body_b64` 幂等重发；若运营配置截止，则仅当渠道按 `out_refund_no` 出具不可逆未出款或封禁证明时走 `terminateActiveRefundTx` 失败退役。不具备该能力的渠道不开放 `channel`。」

9. `[P2] L896 对 L782、L786 | 零净额登记分支仍按旧签名描述，初始 meta 缺字段` | 文中写「以空累计核销量 `{}`、空裁定回执 `{}`…`finalChannelNetFen`」，与 7 参签名不符；初始 `dispute_meta_json` 缺 L786 要求的 `charged_grants: []` 和 `lock_seq`。| 替换：「② 随后在同一事务调用 `closeOpenDisputeTx(tx, order.id, "closed_refunded", "init-"+external_dispute_id, nil, result, nil)`」，并在初始 meta 补 `"charged_grants":[]`、`"lock_seq":0`。

**上一轮闭环情况**：P1-2、3、6、8、9 与 P2-11 在本分区已闭环；P1-10 不在本分区，未核对；P0-1、P1-4、5、7 与 P2-12 部分残留，分别对应上面第 1、8、5、4、2 条。

**未核实**：`go-epay@v0.0.6` 的 `Config` 是否含 `SignType`、`MerchantPrivateKey`、`PlatformPublicKey` 字段（L737）。`go.mod` 版本已确认，结构体字段没查。

---

## 分区 D 报告

FAIL

覆盖说明：partD 675 视图行（原 L922–L1230）已逐段读完。上一轮 9 项中，#1、#2、#4、#6、#7、#8 已闭环；#3、#5 只部分闭环（见下）；#9 的 `settle_seq` 合同不在本分区，未核。

**[P1] L1126 ↔ L1128 ↔ L1139 ↔ L1141 | 接管证明有两个生成点、三种文件名、两套字段名，按 L1139 读文件必然找不到。**
- 证据：
  - 文件名三种：L1126 步骤 d 写 `takeover-proof-<sha256hex>.json`；L1128 步骤 f 写 `takeover-proof-<site_key>.json`，同段又规定 `takeover-proof-<site_key>-<hash>.json`；L1139 开闸读 `takeover-proof-<hash>.json`，L1141 读 `takeover-proof-<site_key>.json`。
  - 生成时机冲突：步骤 d 在步骤 e 公网验证之前就落证明并 CAS 更新 `cutover_proof_hash`，而 L1128 规定 `verified_lock_revision` 取自步骤 e 开始前、证明在公网验证通过后生成。
  - 字段名两套：L1139 比 `build_commit`，L1141 比 `gateway_version` + `git_commit`。
- 替换文字：
  「步骤 d 只做三件事：回环携带目标 Host 验守卫；切 upstream 并移除维护 503；reload。**步骤 d 不生成证明、不写 DB。** 证明唯一生成点为步骤 f 的 `writeTakeoverProofFile`，正常接管、恢复 W1、原地刷新三处共用。证明 JSON 固定字段为 `{site_key, source_sha256, import_batch_id, cycle_id, kind, recovery_attempt_id, verified_lock_revision, public_origin, verified_at, build_commit, upstream_target, nginx_config_sha256}`。按规范化字节算 `cutover_proof_hash`，文件名全文唯一为 `<proof_dir>/takeover-proof-<site_key>-<cutover_proof_hash>.json`（临时文件 → fsync 文件与父目录 → rename；同名同内容复用；旧文件在 DB 引用切走且满 24h 前不删）。`cutover_proof_json.proof_file` 记录该路径，之后才在 `profiles → studio_sites` 事务内执行对应 CAS。W2 开闸、`verifyW1SiteComplete` 与刷新一律按 `proof_file` 读取，校验它等于由 `site_key` + DB `cutover_proof_hash` 推导的路径，并重算 SHA-256。删除 `takeover-proof-<sha256hex>.json`、`takeover-proof-<hash>.json`、`takeover-proof-<site_key>.json` 三种写法，删除步骤 d 的 DB CAS，删除 `gateway_version`/`git_commit` 字段名。」

**[P1] L1139、L1141、L1142 ↔ L1218、L1124 | W2 开闸 handler 被要求在持行锁的事务内做它做不到的核验，照写要么恒 409，要么被实现者跳过。**
- 证据：
  - `controller/misc.go:53` 的 `/api/status` 只有 `version`；`controller/misc.go`、`common/constants.go`、`common/init.go` 均无 commit 标识。给它加字段要改上游 `controller/misc.go`，不在已锁定的 6 文件预算内。
  - L1218 规定工作台 Host 的 `/api/status` 对所有方法硬 404，公网入口读不到构建指纹。
  - `verifyCompletedImportBatchTx` 需要「该 `source_sha256` 对应的一致性快照」，但快照在宿主机 `/www/backup/studio-go-cutover-<ts>/<site>/`（L1124），路径不入证明或 DB；在分区 A–C 中检索 `ImportSnapshot`、`proof_dir`、`proof_file`、`takeover-proof` 均无命中，没有容器挂载约定。
  - handler 还被要求读 nginx 配置代次、持宿主 `flock`、并在持 `profiles → studio_sites` 行锁时发公网请求。
- 替换文字：
  「W2 开闸分两段。
  **脚本段**（宿主机，持站点 flock，`apiduo-cutover preopen <site_key>`）：经回环与公网真实域名携带目标 Host 请求自有 `GET /api/apiduo/site-context`。该接口在自有文件新增只读字段 `build_commit`，取自有包 `-ldflags -X` 注入的变量；不改上游 `controller/misc.go`，不使用 `/api/status`。脚本核对 `build_commit`、`studio_guard_enforced=true`，以及 `nginx -T` 规范化 server 块哈希与 `proxy_pass` 等于证明内 `nginx_config_sha256`/`upstream_target`。任一不符脚本失败，不调用开闸。
  **handler 段**（容器内；不持 flock，事务内不发网络请求，不读 nginx）：锁 `profiles → studio_sites` 后依次执行：① 状态与三方 revision 断言；② 读 `proof_file` 并重算哈希（`/var/lib/apiduo-cutover/<site_key>/` 以 `:ro` 挂入网关容器，列为部署前置门禁）；③ 进程内 `build_commit` 等于证明 `build_commit`，不等返回 409 `RUNTIME_STATE_MISMATCH`；④ 以同目录内容寻址文件 `import-snapshot-<source_sha256>.json` 作为 `ImportSnapshot` 调 `verifyCompletedImportBatchTx`——该文件即步骤 b 用于计算 `source_sha256` 的 32 对象规范化导出，由导入器落盘，路径记入 `cutover_proof_json.snapshot_file`，handler 重算其 sha256 等于证明 `source_sha256`；⑤ 确认无其它 `active` 残留批次；⑥ 执行开闸 CAS。开闸与回切、刷新的互斥只靠 `cutover_mode` + `cutover_proof_hash` 行 CAS。」

**[P2] L1075 ↔ L1077、L1097、L1125 | `current_batch` 对象字面量与「身份五元组全程不可变」矛盾，`kind` 枚举两套（上轮 #3 未完全闭环）。**
- 证据：
  - L1075 要求分配时写五元组、完成时合并写入且不替换。
  - L1077 初始字面量只有 `{import_batch_id, source_sha256, status}`。
  - L1097 步骤 5 用不含 `cycle_id`/`kind`/`recovery_attempt_id` 的整对象覆盖，且字段叫 `reconciled_at`（L1075 叫 `completed_at`）。
  - L1075 的 `kind` 为 `'initial'|'re_takeover'|'rollback_recovery'`，L1125 为 `'takeover'|'rollback_recovery'`。
  - 后果：恢复导入 COMMIT 后崩溃重跑，L1125 的 `kind`/`recovery_attempt_id` 匹配必然失败。
- 替换文字：
  「`kind` 全文唯一枚举为 `'takeover' | 'rollback_recovery'`（删除 `'initial'`/`'re_takeover'`）。L1077 初始写入为 `{"import_batch_id","source_sha256","cycle_id","kind","recovery_attempt_id"(非恢复为 ""),"status":"in_progress"}`。L1097 步骤 5 改为：读出锁内现有 `current_batch`，只合并写入 `status='completed'`、`grant_count`、`group_totals`、`completed_at`、`zero_row_proof`，其余五个身份字段原样保留；写前断言五元组与本轮一致，不一致回滚报 `IMPORT_BATCH_PARTIAL_OR_INCONSISTENT`。全文 `reconciled_at` 统一为 `completed_at`。」

**[P2] L1169 ↔ L1200 | 阶段 1 门禁写「上游文件共 5 个」，漏了 `service/login_verification.go`，且门禁未含原生 TOTP 防重放用例。**
- 证据：L1200 与实测均为 6 个文件；该文件 2→3 块 +5 行，是原生 `ConsumeNativeTOTPStepForLogin` 的唯一接入点。按 L1169 记账会少一块理由，互斥回归也不在门禁里。
- 替换文字：
  「新增触及上游文件：`model/login_verification.go`、`model/user_session.go`、`middleware/rate-limit.go`、`router/api-router.go`、`middleware/auth.go`、`service/login_verification.go` 共 6 个（净增 5 块 34 行，`auth.go` 既有块内 0 新块）。门禁追加：工作台消费 `k+1` 步后原生同码登录失败；原生先消费后工作台重放失败；备用码不写 `totp_step:` 键。」

**[P2] L1161 ↔ L1164、L1168 | `ShouldEnforceStudioGuard` 的名单分支限定语「属于 `studio`/`full`/`coding_compat` 中非工作台旧站」不可判定。**
- 证据：按字面，工作台 Host 被排除在名单分支之外，逐站灰度只能靠 `mode=enforce` 全量开启；而 L1164（未启用 Host 不签发 `st:`）和 L1168（切流、开闸前必须为 true）都依赖它逐 Host 生效，与阶段 3 逐站切流冲突。
- 替换文字：
  「返回 `true` 当且仅当：`mode == 'enforce'`；或 `canonicalHost` 精确命中 `APIDUO_STUDIO_ENFORCE_HOSTS`（与 `mode` 无关）。名单内每个条目启动时必须解析为 Manifest 已登记的 canonical Host（`surface_policy ∈ {studio, full, coding_compat}`），否则 `common.FatalLog`。其余一律 `false`。」

**未证实项（不计入结论）**：L1005 的 loopback 白名单含 `POST /async/v1/images/generations`，且要求启动时核对路由存在、不存在则 fail-fast。我在 `router/` 下未检索到该字面路径的注册，只在 `middleware/apiduo_contract_guard.go` 与测试里出现；它可能由插件路由动态注册。实施第 0 步导出路由表时需确认，否则会启动即退出。

---

## 分区 A1-shortlist 报告

P1 | L108 | 主域不清父域旧 Cookie，新旧并存致刷新必 401 | auth_session.go:372–377 自证浏览器并存且旧副本先发
P2 | L124–L125 | R2/R3 预检顺序与原生相反，非法 Origin 也扣配额 | api-router.go:95/97 原生先 Origin 守卫后限流
P2 | L138 | R2 对失效会话直接 401 不清 Cookie，死 Cookie 残留 | controller/auth_session.go:27–29 原生会清 Cookie
P2 | L107 | .env 置空与「开关 false 保留父域」互斥，回滚失效 | 同段两句冲突；置空不开关则无清理无轮换
P2 | L157 | 字面量直调指针接收者不可编译，上轮 P2 未改 | L156 自述不可直调（本轮未复核源码）

---

## 分区 A2-shortlist 报告

P1 | L306（合同在 L322） | 原生 TOTP 消费未先 TrimSpace，尾随空白可绕过防重放 | L322 首行直判 ValidateNumericCode(code)，非数字即 return nil
P1 | L250 | reconcile 协程自死锁，并挂死全局 OptionMap 读写 | 持 OptionMapRWMutex.Lock 再调内部同样加 Lock 的 rebuild
P1 | L192↔L214 | 无凭据直插：守卫放行与验收“被拒”互斥 | L192② rawCred==nil 立即放行；L214① 断言 0 新增行
P2 | L254/L262/L263↔L255/L258 | GORM 守卫是否对普通键跑 ASCII 白名单自相矛盾 | L262/263 要求 validateOptionKeyASCII；L258 称绝不施加
P2 | L254/L257↔L278 | EpayKey 是否属受管键前后互斥 | L254/257 称其变体命中受管拒绝；L278 称按普通键处理
P2 | L197↔L290/L298 | 锁层号与 users/auth_flows 先后两套并存 | L197 flows(2)→users(3)；L298 users(2)→flows(4)
P2（未核实） | L187 | 独立签发要求 users 行存在，可能打破既有测试 | 上游 CreateUserSession 不读 users；未核对夹具是否建行
P2（未核实） | L268/L283 | 守卫预读请求体未写明回放，原生 handler 可能读空 | 原生用 DecodeJson(c.Request.Body)；本半区无回放条款
