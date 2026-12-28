# 端点探测重新探测与未保存表单编辑 0.0.420 上线记录（apiduo.cn）

> 2026-12-28 18:52 UTC / 2026-12-29 02:52–02:59 CST。发布 tag `apiduo-v0.0.420`（commit `91a6510ba`，push main 自动 patch 自增触发，CI run 52362524576，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.420`（repo digest `sha256:02578752d9d515f2ca9128a7431368933e2a483c17118e458e4ec12c6ebfb766`，本地 image ID `sha256:71f15c64cc9769187ef7e5b54d15c4af5938d808b4549b0a9c759523a145a2fa`）。无 schema 变更。

## 上线内容（审查遗留 P0-3）

1. **探测完成后可重新探测**：按钮不再在 `done` 状态置灰，文案由 `Probed` 改为 `Probe again`（7 语 apiduo 新增 1 键），探测中仍置灰显示 `Probing…`。
2. **输入变更作废旧探测结果**：`base_url`、`key`、`models`、`proxy`、`header_override` 或渠道 id 任一变化时，前端递增请求令牌并忽略在途响应、把 probe 状态重置为 `idle`（文案回到「未探测 · 由已有路由推导」）。
3. **已保存渠道探测采用表单未保存编辑**：
   - 后端 `POST /api/channel/:id/probe_endpoints` 请求体新增 `primary_endpoint`、`advanced_custom`（路由表），并开始把 `base_url` / `key` / `proxy` / `header_override` 作为覆盖值：
     - 空 `base_url` / 空 `key` 沿用渠道存储值（编辑表单不回填密钥，未重填即用存储密钥）；`base_url` 覆盖值经 `validateProbeBaseURL` 校验（非法直接返回 `success=false`）。
     - `proxy` / `header_override` / `primary_endpoint`（指针字段）与 `advanced_custom` 按提交值覆盖。
     - 全部仅在内存副本上生效，**不回写渠道**；探测照常并发、并发取消与鉴权失败中止逻辑不变。
   - 草稿接口同样接受 `primary_endpoint` / `advanced_custom`，草稿探测从此也按表单里的路由 `auth` 发送（与运行时一致）；两接口共享 `applyProbeRequestOverrides` / `probeOtherSettingsWithOverrides`。
   - 前端探测请求现在总是携带 `base_url`、`key`、`model`、`advanced_custom`，并在抽屉传入 `proxy`、`headerOverride` 时一并携带 `proxy`、`header_override`、`primary_endpoint`。
   - `api.ts` 探测载荷类型抽为 `AutofillProbePayload`（`advanced-custom-autofill.ts`）。

## 提交前验证

- Go：`go test ./controller -run TestProbe` 19 例全过（新增：保存渠道表单覆盖命中新 base_url/typed key/表单路由 `x-form-key`、存储渠道不被修改；空覆盖沿用存储 base_url/key；非法覆盖 base_url 拒绝且不发请求；草稿表单路由 auth 生效）；`go test ./router`、`go vet ./controller/ ./router/` 通过。
- 前端：`advanced-custom-endpoint-autofill.test.tsx` 4 例（新增「未保存编辑 + 重新探测 + 输入变更重置」：断言 payload 含 base_url/key/model/proxy/header_override/advanced_custom，点击 `Probe again` 发第 2 次，改动 base_url 后旧证据消失且按钮回到 `Probe upstream endpoints`，再探测发第 3 次）、`advanced-custom-autofill.test.ts` 28 例、`advanced-custom.test.ts` + `apiduo-locales.test.ts` 共 68 例通过；`typecheck`、`lint`、`oxfmt --check` 通过；`markercheck` 预算更新为 `481 files / 2410 blocks / 27995 added / 8894 deleted`（+37 added，附理由）。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.420-20261229-025851` |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.420`，单实例重创 **20 s**（02:58:58–02:59:18） |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:71f15c64…` |
| preflight | `OK=44 WARN=0 FAIL=0` |
| 公网 | apiduo.cn / tokenplan.apiduo.cn 均 `version=0.0.420`；部署窗口访问日志无 5xx |

## 线上冒烟（jump PAT，渠道 #72）

- 空请求体 `{}` → 200，三入口 `native`（沿用存储 base_url/密钥/路由）。
- 覆盖 `base_url=https://ai.rainyun.com`、`key=sk-invalid-override-xyz`、`model=override-model` → 200，`model=override-model`，chat/messages `auth_failed`(401)、responses 因并发取消 `skipped`（覆盖值生效，未落库）。
- 覆盖 `base_url=ftp://bad.example` → `success=false`，`base_url must use http or https`。
- 探测后回读 #72：`base_url` 与三条路由（chat/responses `Authorization`、messages `x-api-key`）未变。
- 审计 `/api/audit` `channel.probe_endpoints` 记录 `mode=saved model=override-model endpoints={chat:auth_failed,messages:auth_failed,responses:skipped}`，无密钥。

## 未动 / 回滚

- 审查列表中 P2 既定边界（Gemini 入口、按 models 分叉、探测验证模型级能力）未在范围内。
- jieapi.cn、tokenduo.cn、jieapi.com 未部署；`docs/apiduo/ops-hosts.md` 仍保留并行会话未提交改动。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.419`；纯代码变更、无数据迁移。
