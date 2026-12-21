> **最终状态（12:30 更新）**：本轮已完成 0.0.367 → 0.0.368 两次发布；Codex deep 诊断发现的问题（remap_hardening 改写 coding_*、Claude 信封类别、任务路径 Retry-After/本地重试、清理脚本空列表风险、E2E hold/outbox 断言）均已修复并在 0.0.368 线上 E2E **112/112 PASS** 验证；夹具已清理。完整结论见 `docs/apiduo/prod-e2e-load-2026-12-21.md`。以下为 0.0.367 初次采集的原始证据。

# Production E2E + Load Test Evidence (2026-12-21)

Target: https://apiduo.cn / https://tokenplan.apiduo.cn (ai-prod, container apiduo-cn)
Version: 0.0.363 -> 0.0.367 (24 commits deployed; 14 had been unpushed local commits)
Release run: 50721329118 (success, tag apiduo-v0.0.367), image digest sha256:47f173047e39a1458427d02164aaf120be856ecb53b196e88cbbb85c73b658fe
Backup before deploy: /www/backup/apiduo-cn/20261221-113239 (28M, mysql_insert_stmts=214)
Preflight after deploy: OK=21 WARN=0 FAIL=0
Migration result: created coding_plan_gate_checks / coding_plan_gate_rebuild_ops / coding_plan_gate_epoches (GORM plural of Epoch) / task_billing_log_outbox; logs.task_event_key + idx_logs_task_event; gate bootstrap marked 2 subscriptions, epoch published to Redis, maintenance leader lease acquired.
Existing subscriptions 7/8/9/13 ledger reconcile: all ok=true, issues=[].

## 1. Backend API E2E (`prod_coding_plan_e2e.py`, run on jump with apiduo.cn PAT)
Log: `backend_e2e_run2.log` (PASS=109 FAIL=2):
1) Test bug (fixed in script): audit_logs ClickHouse is MergeTree, `FINAL` not allowed; audit row was actually present with event_id `202612210337445375440018268d9d6WYLP1MOG`.
2) REAL BUG: remap_hardening channel (prod channel 68 xhx-chat has settings `{"remap_hardening": true}`) rewrites Coding Plan gate errors in controller/relay.go `SetClientFacingActionable`:
   - seat enforced budget exceeded expected 403 code `coding_seat_budget_exhausted`, observed 403 `model_not_authorized` ("This key is not authorized for the requested model.")
   - burst on seat concurrency limit 2: 2 succeeded, 6 got 429 code `rate_limit_exceeded` instead of `coding_seat_concurrency_exhausted`; `Retry-After: 5` header was preserved.
   - model whitelist 403 happens in distributor middleware before relay and still returns `coding_model_not_allowed` correctly.
   - Cause: error_catalog closed mapping has no coding_* codes; SetClientFacingActionable resolves by upstream type/status to generic catalog code/message.
   - Local working-tree fix: controller/relay.go skips client-facing rewrite when `keepStableCodingPlanErrorCode(newAPIError)` (prefix `coding_`), helper + test in apiduo_coding_plan_retry_after.go / _test.go, merge budget added +2 added lines. Not yet committed/deployed.
Coverage that passed: public catalog & ordering; plan create/enable/public visibility/disable; user create/login; admin bind; Team seat CRUD limits/duplicate/version conflict; token CRUD limits; 4 real glm-5-3-flash calls; usage summary/filters/ranges/logs pagination/CSV export; ClickHouse attribution; ledger reconcile and seat projections; delegated scope isolation (/v1/files,/api/usage/token/,/api/log/token,/v1/dashboard/billing/subscription,/v1/realtime 403 coding_scope_not_allowed, /v1/models 200); seat suspend/resume/archive/replacement; Team hard-delete/reset guards message_key; gate rebuild operation_id success + replay idempotent + cross-sub reject + invalid op id reject + DB succeeded + audit outbox delivered + CH audit log present; uncertain list + invalid params + resolve conflict 409 + missing reason rejected; Redis hold released + windows present + no concurrency keys; post-rebuild ledger ok.

Concurrency burst (`gateway_burst.log`, real glm-5-3-flash, max_tokens=32): 2x200 (4.96s,5.77s due 32 reasoning tokens), 6x429 rate_limit_exceeded RA=5; consumed=100, window_5h=window_week=100, concurrency_active=0, ledger ok (2 settled, 0 reserved). model-not-allowed: 403 coding_model_not_allowed in 0.05s.

Announcements E2E (existing script): 50/50 PASS (`announcements_e2e.log`).

## 2. Frontend E2E (bsk anonymous + puppeteer isolated contexts)
Anonymous:
- `/` zh: TTFB 468ms, DCL 1033ms, load 1216ms (goto networkidle2 2428ms), 23 JS files, JS transfer 976KB / decoded 3.03MB, locale-zh only, 4 API calls, 0 console errors.
- language switch to en: locale-en loaded on demand (only locale-zh + locale-en requested), localStorage i18nextLng=en, h1 translated.
- `/pricing` zh: DCL 1048/load 1330, 31 JS, JS transfer 1.02MB/decoded 3.14MB, /api/pricing 254ms 11KB gzip, 101 models, 0 errors. Screenshot 03 (en) shows 3-col grid.
- `/coding-plan`: DCL 1326/load 1520, 14 JS, 694KB transfer/2.13MB decoded, /api/apiduo/coding-plans/public 159ms, plans Lite/Pro/Max/Ultra/Team, 0 errors.
- `/sign-in`, `/announcements` (anon -> /sign-in): expected 401 `/api/user/auth/refresh` console noise.
User console (`frontend_user_e2e.log`): 22 checks PASS — announcement modal "I have read" dismisses; overview shows Team plan & #17/#18; Team page lists groups incl archived, 5/5 limit, Subscription picker switch to #18, Create group ui-group via modal; API tokens lists keys & revoked state; Create token dialog team select, creates ui-token and shows plaintext once; Usage shows glm-5-3-flash requests and Export CSV/filters; Invite & earn card; 0 pageerror/console error/API >=400.
Admin (`frontend_admin_e2e.log`): 5 checks PASS on `/system-settings/site/coding-plan` with fresh root temp user — plans Lite/Pro/Max/Ultra/Team, Enable Coding Plan, Display name, readiness (Ready for sale, on-sale 5, coding channels 1).
Notes: role 10 admin gets 403 on /system-settings (root-only by design). Changing role in DB directly while user cache held old role caused 403 for /api/option; fresh root login worked (not product bug).

## 3. Load / Perf
Direct app loopback on ai-prod 127.0.0.1:39047, read-only mixed endpoints (`load_direct_app.log`):
- baseline containers: app 68MB/0.05% CPU, mysql 1.425GB, redis 6.9MB, CH 3.3-3.5GB/467% CPU (background merges), CH MemoryTracking ~1.51GB (down after restart).
- stage1 20 workers 8s: 15,126 req, 1877 qps, 0 errors, statuses 200=11439 / 429=3687; latency p50 9.0ms p95 22.6ms p99 30.3ms max 83.6ms; app CPU spike 548%, mem 111MB; MySQL 253%; Redis 25%.
- stage2 60 workers 10s: 18,661 req, 1745 qps, 0 errors, statuses 200=13972 / 429=4689; p50 29.1ms p95 79.8ms p99 112.5ms max 180.5ms; app CPU 575% spike, mem 124.8MB; no app error/panic logs. 429 ratio ~25% from single-source-IP app rate limit, not failures.
Edge load (`load_edge_jump.log`, `load_edge_local.log`):
- jump->apiduo.cn 8 workers 6s: 4,471 req, 742 qps, 200=3500 / 429=971, p50 7.5ms p95 20.6ms p99 26.7ms.
- local mac->apiduo.cn 8 workers 6s: 350 req, 57 qps, all 200, p50 99.8ms p95 440.7ms p99 739.5ms (cross-border jitter).
- compression: /api/pricing 199,558B -> gzip 10,597B; static JS cache-control public max-age=31536000 immutable + gzip; HTML no-cache gzip.
Gateway burst: see section 1. Total real model cost of tests: ~4 calls in backend E2E + 2 burst calls (consumed 100 quota) + 1 failed budget concurrency rejected no upstream.

## 4. Other observations
- Production Team plan (plan id 9, title Team, enabled=true, price 5000) has `coding_team_seats=0`, `coding_seat_token_limit=0`, `coding_seat_concurrency_limit=0`: buyers of the on-sale Team plan do not get grouped-key/Team capabilities; feature only works when plan has coding_team_seats>0 (our fixture plan did). Config/product decision needed.
- Actual DB table name is `coding_plan_gate_epoches` (GORM inflection), docs/preflight README said `coding_plan_gate_epochs`; fixed README line.
- Admin UI has no gate rebuild button (admin API only) — maybe intentional/feature gap.
- ClickHouse container baseline CPU 330-470% (system merges), memory 3.3-3.5GB / 6GB container, MemoryTracking 1.5GB post-restart; earlier pre-restart report 4.85GB near 5G limit — ongoing capacity risk to watch under real traffic.

## 5. Working tree changes pending review/commit
```
controller/relay.go                              +3 -1 (skip hardening rewrite for coding_*; comment)
controller/apiduo_coding_plan_retry_after.go     +8 (keepStableCodingPlanErrorCode)
controller/apiduo_coding_plan_retry_after_test.go +8 (unit test)
deploy/prod/README.md                            coding_plan_gate_epoches name fix
.apiduo/merge-budget.txt                         added 20190 -> 20192 with reason
```
Tests run: `go test ./controller -run 'TestKeepStableCodingPlanErrorCode|TestApplyCodingPlanRetryAfterHeader'` PASS; markercheck PASS.
