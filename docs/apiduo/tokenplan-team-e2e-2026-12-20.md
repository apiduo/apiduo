# Token Plan Team 端到端验收报告（2026-12-20）

> 基地：`deploy/local` 本地生产形态基座（MySQL 8.2 + ClickHouse 25.8 + Redis 7.4.12 `local-redis-1` + mock 上游 `apiduo-local-mock`），应用容器 `apiduo-local-app`（127.0.0.1:39047）。
> 被测版本：干净 worktree 检出 `9a96f109e`（Team 六个提交的最后一个），`GOOS=linux GOARCH=arm64` 重建二进制后替换容器镜像内二进制并重启；未带入工作区并行任务的未提交改动。
> 脚本：`deploy/local/e2e/coding_plan_team_e2e.py`（API 级全链路，89 项断言）、`deploy/local/e2e/coding_plan_team_restart_check.py`（重启恢复）。
> 关联审计：[`tokenplan-team-complexity-audit-2026-12-20.md`](tokenplan-team-complexity-audit-2026-12-20.md)。

## 1. 升级与迁移（首次以新版本启动）

- 旧库启动新二进制：`AutoMigrate` + `EnsureCodingPlanSchema` 自动建出新表 `coding_plan_seats`、`coding_plan_usage_events`、`coding_plan_seat_usage`、`coding_plan_gate_compensations`、`coding_plan_seat_budget_alerts`、`audit_outbox`；`subscription_plans` / `user_subscriptions` 补出 `coding_team_seats`、`coding_seat_token_limit`、`coding_seat_concurrency_limit`、`coding_window_generation` 等新列。
- 首次启动写入 `options.coding_plan_setting.log_attribution_epoch = 1797734142`（归因截点）。
- 启动全量 gate 校验 `ReconcileAllCodingPlanGateStates` 在服务就绪（约 0.5 s）完成后运行，启动日志无迁移 / 重建报错。
- 第二次重启（迁移重复执行）同样无报错。

## 2. E2E 脚本结果：89 项断言全部通过

每次运行创建独立夹具（Team 计划 5 组 / 每组限 2 Key / 每组默认并发 2、普通用户、绑定订阅、分组与 `sk-coding-*` Key），不依赖历史数据。命中真实网关（mock 上游 `mock-gpt` 固定价 0.01 USD → 5000 quota/次）。

| 段落 | 断言 | 内容摘要 |
|---|---:|---|
| 0 夹具 | 6 | 建 Team 计划草稿并上架（三个 Team 字段回显）、建用户、管理员绑定订阅（快照带 Team 字段） |
| 1 Key 分组 | 16 | legacy 分组自动生成且不占名额；建 soft/enforced/shared 分组并回显 `effective_concurrency_limit`（继承 2 / 覆盖 1）；并发上限 5 超过订阅并发 4 被拒；软预算 0 被拒；建满 5 个分组后第 6 个 `coding_team_seat_limit_reached`；重名 `coding_team_seat_name_taken`；PATCH 版本递增；陈旧 `expected_version` → `coding_team_version_conflict`；管理端计划三个 Team 字段往返 |
| 2 Key | 8 | 不选分组 `coding_team_seat_required`；legacy 不可新建；同组第 3 把被拒 `coding_team_seat_token_limit_reached`；Key 清单带 `seat_id/seat_name`；明文 `sk-coding-*` 仅创建响应返回 |
| 3 调用 / 归因 / 看板 | 30 | 5 次真实调用（alice 3 次 / ci-bot 1 次 / project-x 1 次）→ `/usage` 5 请求、25000 额度；分组聚合（alice 15000、ci-bot 5000、project-x 5000，含 `cycle_consumed`）；Key 聚合（alice-mac 15000、alice-ci 0、ci-main 5000、proj-key 5000）；模型聚合；`coverage` 无未归属；`options` 独立于筛选不收缩；seat/token/model 筛选；7d/14d/30d 区间；明细游标分页 5 行无漏无重且净额=汇总；CSV（BOM + 新表头「原始提交额度 / 净消耗额度」+ 5 行）；ClickHouse `logs` 5 条归因（订阅 / 分组 / Key / 原始请求号 / 事件类型）；P0/P1 混合归因组合；管理端 `ledger/reconcile` `ok=true`、余额 25000 = 事件余额、5 笔已结算、0 在途 |
| 4 预算提醒 | 3 | 阈值行入队：alice 80/95/100（100%）+ ci-bot 80（83%）；30 s 维护任务全部转为 `sent`；百分比正确 |
| 5 暂停 / 恢复 / 归档 | 12 | 暂停后调用 403 `coding_seat_disabled`；恢复可继续（软预算已达 133% 不拦截）；归档分组 → 组内 Key 变 `revoked`、调用 403 `coding_token_revoked`；名额释放 5→4 且可新建 replacement；归档分组历史仍可筛选（5000/1 请求），`options.seats` 含 archived；`cycle_consumed` 不受筛选影响（alice 20000） |
| 6 委派隔离 | 5 | 委派 Key 访问 `/v1/files`、`/api/usage/token/`、`/api/log/token`、`/v1/dashboard/billing/subscription` → 403 `coding_scope_not_allowed`；`/v1/models` 200 |
| 7 Team 守卫 | 3 | 管理端硬删返回 `message_key=Team subscriptions cannot be deleted; cancel the subscription instead`；批量清零返回 `message_key=Team subscription usage cannot be reset`；被拒后订阅仍 active、`amount_used=30000` 不变 |
| 8 最终对账 / 补偿 | 3 | `ledger/reconcile` `ok=true` 且 30000=30000；各席位投影 alice 20000 / ci-bot 5000 / project-x 5000；`coding_plan_gate_compensations` 无 `resolved_at=0` 残留 |
| 9 Redis 重建（周期） | 3 | 删除该订阅全部 `coding:v1:window:*` 与订阅并发键 → 读数归零（损坏生效）→ 30 s 周期 Reconcile 自动恢复 `window_5h_used=window_week_used=30000`（settled-only 订阅、无在途请求）→ 账本仍 ok |

## 3. 重启恢复：启动全量校验重建 Redis

`coding_plan_team_restart_check.py`（对第 2 节 fixture 订阅 7）：

1. 重启前 `window_5h_used=window_week_used=30000`；
2. `DEL` 全部窗口键 → 读数归零；
3. `docker restart apiduo-local-app` → 0.8 s 后 `/api/status` 恢复 `success=true`；
4. **未等 30 s 周期 ticker**，启动全量校验已把两窗恢复为 30000（证明 `ReconcileAllCodingPlanGateStates` 对 settled-only 订阅生效，即 `9a96f109e` 修复的「重建盲区」）；
5. 启动日志无 gate 重建 / 迁移报错；重启后账本 `ok=true`、`amount_used=30000`。

## 4. E2E 中的额外发现

### 4.1 【确认的升级回归】旧版合法重置的窗口在升级后被重建「复活」（对应 Codex 审计 §5.4）

本地库天然存在一条旧版重置记录：订阅 1（user 4）`coding_reset_used=1`、`coding_last_reset_at=1797526488`（2026-12-18 00:54:48），其 3 条 settled reservation：

| reservation | reserved_at | 相对重置 | 金额 |
|---|---:|---|---:|
| `...bGu5nezU` | 1797526473（00:54:33） | **重置前 15 秒** | 5000 |
| `...w59gYYr0` | 1797534527（03:08:47） | 重置后 | 5000 |
| `...2J3Z8ZqR` | 1797535693（03:28:13） | 重置后 | 5000 |

旧版重置只清 Redis 窗口、递增 `coding_reset_used`，不写代际；升级后新列 `coding_window_generation` 与旧 `coding_plan_reservations.window_generation` 都默认为 **0**。新版本首次启动的启动全量校验把重置前那条也视为当前代际窗口成员并重建回 Redis。实测升级后：

- `GET coding:v1:window:long:used:1` = **15000**（正确值应为重置后 10000）；
- `ZRANGE coding:v1:window:long:subscription:1` 含 `...bGu5nezU`（重置前 15 秒的请求）；
- `window:short` 为空（3 条都在 5h 之前，吻合）。

影响：任何在升级前 7 天内用过「窗口用量重置」的存量 Coding 订阅，升级后长窗已用额度被多算（重置前的消耗复活），直接压缩其窗口可用量。**开放 Team / 发布前必须修**：迁移时对 `coding_reset_used > 0` 且无法证明重置边界的旧订阅建立代际分界（例如把其 `coding_window_generation` 置为 1 并同步旧 reservation，或按 `coding_last_reset_at` 给旧订阅 reservation 写 `window_generation=0`、订阅升 1 并令旧代际排除，无法证明的边界按最小风险处理）。

### 4.2 并发租约释放时序（符合实现预期的观察，不是缺陷）

`concurrency_limit=1` 的分组在响应返回后立刻发起下一请求时，可能短暂收到 429 `coding_seat_concurrency_exhausted`（结算收尾时释放租约）；按 `Retry-After: 5` 重试即可通过。E2E 脚本里的连续调用加了 0.4 s 退避重试。

### 4.3 本地基座注意项

`CRITICAL_RATE_LIMIT_ENABLE=true`（20 次 / 20 分钟 / IP）同时限流登录与 `POST /coding-plan/tokens`，连续重跑 E2E 会互相耗尽窗口；脚本启动时清理 `rateLimit:v2:ip:CT:*` 与 `GA:*` 键。

## 5. 结论

- Team 六个提交在真实 MySQL 8.2 + ClickHouse + Redis 形态下端到端可用：建分组/发 Key/调用/归因/用量/导出/提醒/强制预算/暂停/归档/隔离/守卫/账本对账/Redis 重建 89 项全过，重启恢复通过。
- 端到端复现并坐实了 Codex 审计中的高风险升级问题 §5.4（旧重置复活），存量数据实测已发生（订阅 1 长窗 15000 vs 应为 10000）。其余高风险项（§5.2 软提醒入队与资金事务耦合、§5.3 预算进度读日志而非投影、§5.5/§5.6 恢复期准入缺口、§5.7 任务差额外层重放、§5.8 通用自动重置与 Team 冲突）为代码级确认，建议按审计方案 M 收敛后再开放 Team。

## 6. 方案 M 收敛后复验（2026-12-20 11:52–11:57）

被测版本：`0291dd36f`（方案 M 收敛提交；本地真实基座 MySQL 8.2 + ClickHouse 25.8 + Redis 7.4.12 + mock 上游，新二进制 `planm-12201152` 重启升级）。脚本已同步新契约。

- `coding_plan_team_e2e.py`：**93 项断言全过 / 0 失败**。覆盖新站无 legacy 分组与 team/enable 入口、分组名额/版本/并发上限、Key 强制归属有效分组、真实调用与归因、用量看板改用 `occupied_quota`（投影口径，不受 range/filter 影响）、移除 coverage/recent/gate_sampled_at、CSV 12 列新表头（分组ID/KeyID/累计正向扣费/净消耗/原始请求ID）、预算提醒默认关闭 → 管理端开关开启 → 后台扫描入队（80/95/100%）→ 投递 sent、暂停/恢复/归档、委派隔离、Team 硬删/清零 message_key、账本对账 `check_scope=ledger_and_projection`、补偿表无 pending、删除 Redis 窗口后周期轮转恢复 30000。
- `coding_plan_team_restart_check.py`：**11 项全过**。清窗 + `docker restart` 后窗口保持 0（启动全扫已移除）；管理员 `POST /api/apiduo/admin/coding/subscriptions/:id/gate/rebuild` 返回 `rebuilt=true` 后窗口恢复 30000、账本 ok、审计 outbox 写入 `coding_plan.gate_rebuild`、并发占用 0。
- 复验中发现并修复：空分组订阅的 `concurrency_available` 在无席位时错误返回 false（现已按 Redis 就绪返回 true，并补 `TestCodingPlanSeatListEmptyConcurrencyAvailable`）。
