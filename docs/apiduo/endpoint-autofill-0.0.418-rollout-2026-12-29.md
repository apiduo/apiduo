# 端点探测鉴权复用/密钥脱敏/自动补全 auth 规则修复 0.0.418 上线记录（apiduo.cn）

> 2026-12-28 18:18 UTC / 2026-12-29 02:18–02:24 CST。发布 tag `apiduo-v0.0.418`（commit `74429f6ec`，push main 自动 patch 自增触发，CI run 52356468538，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.418`（repo digest `sha256:50d3c2181dce1372bc94ee15678d1ea0cf337ddb94c9daa40aa49190b47786c1`，本地 image ID `sha256:c891f0b92e93f84b5f932eb5433b003d3e60bd2ea2a8860a01c9a20f572c8ebd`）。无 schema 变更。

## 上线内容（0.0.417 审查后的三项修复）

1. **已保存渠道探测复用路由级 `auth`**（`controller/channel_endpoint_probe.go`）
   - 新增 `probeAdvancedCustomConfig` 读取渠道 `advanced_custom`（含 `primary_endpoint` 回退）与 `probeAuthForEndpoint`：先取 `MatchPathForModel(入口路径, model)` 命中的路由 auth（header / query / none，`{api_key}` 模板渲染）；入口无匹配路由时回退首个显式 auth 路由（按模型过滤优先）；全无则沿用默认头（Bearer；messages 额外 `x-api-key` + `anthropic-version`）。
   - 路由 auth 为 `type=none` 时不发送任何凭据；路由未声明 auth 时保持默认头。
   - 网络错误脱敏沿用 `sanitizeAdvancedCustomRequestError`，query 鉴权时 URL 中的密钥同样被替换。
2. **响应体 `detail` 脱敏渠道密钥**：`probeResponseSnippet` 在截断前用 `redactProbeSecret` 将密钥原文、URL query/path 转义形态替换为 `[REDACTED]`，避免上游 401/400 回显 key 进入控制台响应。
3. **自动补全 `pickDraftAuth` 规则**（`web/src/features/channels/lib/advanced-custom-autofill.ts`）
   - 已有路由全部使用同一个非默认自定义 auth（自定义 header / query / none）→ 整体继承；
   - 否则沿用发往同一上游端点的已有路由 auth（如 chat 路由显式 `x-api-key`，转 chat 的新路由也用它）；
   - 否则用目标入口默认 auth：原生 `/v1/messages` → `x-api-key`，其余 → `Authorization: Bearer`；转换路由用转换器默认。
   - 修复 #72 混合鉴权渠道删除 messages 后补回 Bearer、仅 messages 渠道 probed-native 补 chat 得到 x-api-key 的问题。
4. 原型 `docs/apiduo/advanced-custom-autofill-prototype.html` 默认鉴权说明同步（messages → x-api-key，其余 Bearer）。

## 提交前验证

- `go test ./controller -run TestProbe`（新增 4 例：路由 header/query/none 鉴权、无 auth 路由回退默认、缺失路由回退显式 auth、响应体密钥脱敏含 URL 转义）通过；`go test ./router` 通过；`go vet ./controller/ ./router/` 通过。
- 前端 `advanced-custom-autofill.test.ts` 26 例（新增 4 例：混合鉴权渠道补回 x-api-key、messages-only 渠道原生 chat 补 Bearer、共享自定义 auth 整体继承、同上游端点 auth 继承）通过；`advanced-custom.test.ts` + `apiduo-locales.test.ts` 共 66 例通过；`typecheck`、`lint`、`oxfmt --check` 通过；`markercheck` 合并面不变（481 / 2410 / 27949 / 8894）。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.418-20261229-022247` |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.418`，单实例重创 **21 s**（02:22:53–02:23:14） |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:c891f0b9…` |
| preflight | `OK=44 WARN=0 FAIL=0` |
| 公网 | apiduo.cn `/api/status` 200 `version=0.0.418`；部署窗口访问日志无 5xx |

## 线上冒烟（jump PAT）

- `POST /api/channel/72/probe_endpoints` → 200，chat/responses/messages 均 `native`(400)；#72 的 messages 路由为 `x-api-key`，新探测只用路由 auth（不发 Authorization）仍判定 native。
- `POST /api/channel/probe_endpoints` 草稿 + 无效 key → 200，chat=`auth_failed`(401)、其余 `skipped`，detail `POST {} → 401 · authentication failed: Invalid token (request id: …)`。

## 未动 / 回滚

- jieapi.cn、tokenduo.cn、jieapi.com 未部署；`docs/apiduo/ops-hosts.md` 仍保留此前并行会话未提交改动。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.417`；纯代码变更、无数据迁移。
