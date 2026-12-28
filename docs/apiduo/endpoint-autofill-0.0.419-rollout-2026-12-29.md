# 端点探测 P1 收尾（审计 / SSRF / 并发 / 超时 / base_url 提示 / 组件测试）0.0.419 上线记录（apiduo.cn）

> 2026-12-28 18:34 UTC / 2026-12-29 02:34–02:40 CST。发布 tag `apiduo-v0.0.419`（commit `5e1a6de61`，push main 自动 patch 自增触发，CI run 52359299391，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.419`（repo digest `sha256:7d1fff618ad7bccd55d43f8499df94cc45f497a7ea2fb6e52ddbf86dcb20f6ce`，本地 image ID `sha256:edf124a84e10ed85e2327a2114b3090493c9fafd074b81b9ec725a207028a5dd`）。无 schema 变更。

## 上线内容（0.0.417/0.0.418 审查的 P1 项）

1. **审计事件**：两个探测接口写入 `channel.probe_endpoints`（`recordManageAudit`）。
   - 已保存渠道：`mode=saved`、`channel_id`、`model`、`endpoints`（各入口结论 native/missing/auth_failed/…）。
   - 草稿：`mode=draft`、`base_url`（`sanitizeProbeAuditBaseURL` 去掉 userinfo/query/fragment）、`model`、`endpoints`。
   - 不写渠道密钥与响应体片段。
2. **草稿探测 SSRF 防护**（`newProbeDraftGuard`）：
   - 复用 `common.NewSSRFProtectionFromFetchSetting`（私有/保留/回环/链路本地段拦截，端口 1–65535 不限，无域名/IP 名单）。
   - 校验草稿 `base_url`；并把同一 guard 挂到探测 HTTP client 的 `CheckRedirect`（最多 5 跳），阻止公网地址重定向到内网/元数据地址。
   - 草稿带 `proxy` 时仅校验字面量 IP、域名交由代理解析（`ApplyIPFilterForDomain=false`）。
   - 已保存渠道不设防（base_url 由渠道写者保存，relay 与 `/api/channel/test/:id` 已可达）；`CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK=true` 可放行内网自建上游。
3. **并发探测与可配置超时**：
   - 三入口改为并发 `POST {}`；任一入口返回 401/403 立即取消其余 in-flight 请求（共享 ctx cancel），并把其余入口统一标 `skipped`（结果与完成先后无关）。最坏耗时由 3×超时 降为 1×超时。
   - 单入口超时读 `CHANNEL_PROBE_TIMEOUT_SECONDS`（默认 5，夹取 1..30 秒）。
4. **base_url 路径后缀提示**：
   - 新增 `baseUrlHasApiPathSuffix`（路径含 `v1` 段或 `/chat/completions`、`/responses`、`/messages`、`/completions`、`/embeddings` 尾缀）。
   - 弹窗转发页签面板显示琥珀色提示（说明探测/转发会拼出 `/v1/v1/…`，请把路径写进 `upstream_path`）；7 语 apiduo 语言包新增 1 键。
5. **前端组件级测试**：新增 `web/src/features/channels/components/__tests__/advanced-custom-endpoint-autofill.test.tsx`（mock `../../api`）覆盖：保存渠道探测（断言调用参数与行证据）→ 一键补全 → 撤销 → 再补全 → 保存产出三条路由；草稿渠道 401 鉴权失败提示且补全禁用；base_url 后缀提示。另补 `baseUrlHasApiPathSuffix` 单测 2 例。

## 提交前验证

- Go：`go test ./controller -run TestProbe`（含新增 SSRF 拒绝、guard/代理/环境变量、超时夹取、并发取消计时、草稿与保存渠道审计落库断言）、`go test ./router`、`go vet ./controller/ ./router/` 全过。
- 前端：`advanced-custom-autofill.test.ts` 28 例、新组件测试 3 例、`advanced-custom.test.ts` 与 `apiduo-locales.test.ts` 共 71 例通过；`typecheck`、`lint`、`oxfmt --check` 通过；`markercheck` 预算更新为 `481 files / 2410 blocks / 27958 added / 8894 deleted`（+9 added，附理由）。
- `check-copyright` 报告的 3 个文件为并行会话既有改动，未触碰。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.419-20261229-023859` |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.419`，单实例重创 **20 s**（02:39:05–02:39:25） |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:edf124a8…` |
| preflight | `OK=44 WARN=0 FAIL=0` |
| 公网 | apiduo.cn / tokenplan.apiduo.cn 均 `version=0.0.419`；部署窗口访问日志无 5xx |

## 线上冒烟（jump PAT）

- `POST /api/channel/72/probe_endpoints` → 200，三入口均 `native`，耗时 0.46s（并发）。
- `POST /api/channel/probe_endpoints` 草稿指向 `http://169.254.169.254`、`http://127.0.0.1:8080`、`http://10.0.0.10/v1` → `success=false`，消息 `target URL is not allowed: private IP address not allowed: …; set CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK=true …`。
- 草稿 rainyun + 无效 key → 200，三入口均 `auth_failed`(401)（并发同时发出；前端任一 auth_failed 即报鉴权失败并禁用补全）。
- 审计：`GET /api/audit/?p=1&page_size=8&category=operation` 可见 `channel.probe_endpoints` 两条——`mode=saved channel_id=72 endpoints={chat:native,responses:native,messages:native}` 与 `mode=draft base_url=https://ai.rainyun.com endpoints={…auth_failed}`，`has_secret=false`。

## 环境变量 / 运维提示

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `CHANNEL_PROBE_TIMEOUT_SECONDS` | `5` | 单入口探测超时秒数，夹取 1–30 |
| `CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK` | `false` | `true` 时草稿探测允许回环/内网目标（自建/内网上游） |

## 未做 / 回滚

- 审查清单中仍剩余项：探测完成后按钮置灰不可"重新探测"、已保存渠道探测不采用表单未保存编辑（原 P0-3，未在本轮范围）；P2 既定边界不变。
- jieapi.cn、tokenduo.cn、jieapi.com 未部署；`docs/apiduo/ops-hosts.md` 仍保留并行会话未提交改动。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.418`；纯代码变更、无数据迁移。
