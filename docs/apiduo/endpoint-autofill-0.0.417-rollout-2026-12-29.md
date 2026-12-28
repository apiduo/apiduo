# 高级自定义渠道入口自动补全与端点探测 0.0.417 上线记录（apiduo.cn）

> 2026-12-28 18:00 UTC / 2026-12-29 02:00–02:07 CST。发布 tag `apiduo-v0.0.417`（commit `83b0d0490`，push main 自动 patch 自增触发，CI run 52353281297，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.417`（manifest digest `sha256:bd982a7e795f9d730b59d0719897c5ad121ce51a164cf6b437c9ded5a41baed2`，本地 image ID `sha256:251ddc2be22539b987f7f1328e9c0346a5a5cd13218a64172d8d6a67f6925bbe`）。无 schema 变更。

## 上线内容

- 后端新增端点探测接口（`controller/channel_endpoint_probe.go`，`APIDUO:endpoint-probe` 块）：
  - `POST /api/channel/:id/probe_endpoints`：已保存渠道，使用存储的 base_url / key / proxy / header_override / 首个模型。
  - `POST /api/channel/probe_endpoints`：未保存渠道草稿，只读内存，不落库。
  - 对 `/v1/chat/completions`、`/v1/responses`、`/v1/messages` 各发一次 `POST {}` 空 JSON 请求（5s 超时、响应体限读 8KiB、不重试）：400/413/422/429 或 2xx JSON → `native`；404/405/501 或 400 含 `Invalid URL`/HTML 兜底 → `missing`；401/403 → `auth_failed` 并中止其余端点（`skipped`）；5xx/超时 → `unknown`。不消耗 token，detail 截断 120 rune 并脱敏 key。路由注册在 `router/channel-router.go`，权限 `authz.ChannelOperate`。
- 前端新增 `web/src/features/channels/lib/advanced-custom-autofill.ts`：三入口计划推导（已有/原生/转换/不支持）、探测结果合并、路由草稿生成；偏好为 chat↔responses（good）优先、messages 优先转 responses（保留 hosted web_search）；覆盖全部 8 种原生组合与 401/前缀路径边界。
- 渠道编辑弹窗转发路由页签顶部新增「入口自动补全」面板（默认勾选、探测上游端点、一键补全、撤销）；只补缺失入口，不覆盖已有路由，不写 `primary_endpoint`。抽屉传入 `channelId`/`apiKey`。
- 7 语 apiduo 文案补齐 27 键、`marks.ts` 登记 `channel:endpoint-autofill`、合并预算更新为 `481 files / 2410 blocks / 27949 added / 8894 deleted`；附交互原型 `docs/apiduo/advanced-custom-autofill-prototype.html` 与真实组件预览截图 `docs/apiduo/autofill-preview-screens/`。

## 提交前验证

- `go test ./controller -run TestProbe`、`go test ./router`、`go vet ./controller/ ./router/` 通过。
- 前端 `typecheck`、`lint`、`oxfmt --check`、`check-copyright` 通过；`advanced-custom-autofill.test.ts`（24 例）、渠道组件测试与 `apiduo-locales.test.ts` 通过。
- 真实弹窗组件本地预览（无头 Chrome，模拟探测接口）9 张截图无 JS 报错，深/浅色与英文界面正常。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.417-20261229-020545`（compose/env/inspect/status-before/mysql dump） |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.417` → `deploy-apiduo-cn.sh 0.0.417`，单实例重创 **21 s**（02:05:45–02:06:12） |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:251ddc2b…` |
| preflight | `OK=44 WARN=0 FAIL=0` |
| 公网 | apiduo.cn `/api/status` 200 `version=0.0.417`、`coding_plan_enabled=true`；tokenplan.apiduo.cn `version=0.0.417`、`surface=coding` |
| 日志 | 部署窗口内 `apiduo.cn.log` 无 5xx；应用日志无 panic/fatal |

## 线上冒烟（经 apiduo.cn 公网 + jump PAT）

- `POST /api/channel/72/probe_endpoints`（rainyun 渠道）→ 200 `success=true`，三端点均 `native`（`POST {} → 400 · endpoint exists: Model name not specified`），耗时 1.7s。
- `POST /api/channel/probe_endpoints` 草稿 + 无效 key → 200 `success=true`，chat=`auth_failed`(401)、responses/messages=`skipped`，耗时 129ms。
- 无 PAT 调用两个接口 → 401 `AUTH_UNAUTHORIZED`。

## 未动 / 回滚

- jieapi.cn（core-4，0.0.416）、tokenduo.cn、jieapi.com 本次未部署。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.416`（或 `deploy-apiduo-cn.sh 0.0.416`）；纯代码变更、无数据迁移，回退后旧前端不再调用新接口即可。
