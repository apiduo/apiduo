# 自动补全纳入 Gemini、messages↔gemini 放行与探测证据本地化 0.0.421 上线记录（apiduo.cn）

> 2026-12-28 19:23 UTC / 2026-12-29 03:23–03:30 CST。发布 tag `apiduo-v0.0.421`（commit `d8a2a4e44`，push main 自动 patch 自增触发，CI run 52367859881，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.421`（repo digest `sha256:1d99f0ef5dabcf75df7154e2bcb6d0bd34bed8cf217b0cea2c60c2edb3c7cc0f`，本地 image ID `sha256:7c1fd4d6ce74767fec4c6da84708df47976bc56f8364a81bd3b2c1cf0dd1703c`）。无 schema 变更。

## 上线内容（P2 收尾；按用户决定不加模型级探测 A/B）

### P2-1a 自动补全 / 探测扩展为四个文本入口
- 前端 `AUTOFILL_ENDPOINTS` 新增 `gemini`（`/v1beta/models/{model}:generateContent`）；`endpointKeyFromUpstreamPath` 识别 `:generateContent` / `:streamGenerateContent`；新增 6 个转换器入口（chat↔gemini、responses↔gemini 质量 fair；messages↔gemini 质量 `discouraged`，UI 以琥珀色徽标展示）；目标偏好表补充 gemini（同质量优先 responses）；`findRoute` 识别 `:streamGenerateContent` 入站路由为已有 gemini 端点。
- 后端探测新增第 4 端点 `gemini`：路径按探测模型名展开 `{model}`；无模型名时该端点返回 `unknown` + `detail_code=model_required` 且不发请求；默认鉴权为 query `key`（来自路由 auth 时按路由鉴权走）。

### P2-1b 放行 messages ↔ gemini 转换器
- `relayconvert`：导出 `ConverterClaudeMessagesToGeminiContent`（`claude_messages_to_gemini_generate_content`）与 `ConverterGeminiContentToClaudeMessages`（`gemini_generate_content_to_claude_messages`）。
- `relaykit/dto`：白名单（`IsAdvancedCustomConverterAllowed`）与路径校验（`validateAdvancedCustomConverterPath`）放行；前者仅允许入站 `/v1/messages`，后者仅允许 `:generateContent`/`:streamGenerateContent` 入站。
- 58 适配器（`relay/channel/advancedcustom/adaptor.go`）：
  - `ConvertClaudeRequest` 新增 Claude→Gemini（经 `ConvertRequestByID` 两步链，返回 `*dto.GeminiChatRequest`）。
  - `ConvertGeminiRequest` 新增 Gemini→Claude（返回 `*dto.ClaudeRequest`）。
  - `DoResponse`：Claude→Gemini 回包交 `geminiAdaptor.DoResponse`（按客户端格式转回），Gemini→Claude 回包交 `claudeAdaptor.DoResponse`。
  - `shouldUseGeminiStreamURL` 纳入 Claude→Gemini（流式改 `:streamGenerateContent?alt=sse`）；`shouldApplyClaudeHeaders` 纳入 Gemini→Claude（补 `anthropic-version` 等 Claude 头）。
- 前端 `ADVANCED_CUSTOM_CONVERTER_OPTIONS` / `getAdvancedCustomConverterDefaults` / `isConverterPathAllowed` / `AdvancedCustomConverter` 类型同步；默认值：Claude→Gemini 上游 `geminiGenerateContentPath` + query key；Gemini→Claude 上游 `/v1/messages` + `x-api-key`。

### P2-3 探测证据结构化与前端本地化
- `probeEndpointResult` 新增 `detail_code`（枚举 13 种：endpoint_exists / endpoint_responded / not_found / authentication_failed / html_response / unexpected_status / probe_timed_out / network_error / skipped_auth_failed / invalid_probe_request / invalid_header_override / client_unavailable / model_required）与 `detail_snippet`（已脱敏截断的上游原文）；`detail` 英文串保留。
- 前端 `AutofillProbeEndpoint` / `AutofillRow` 携带 `detail_code` / `detail_snippet` / `detailStatus`；弹窗按 `PROBE_DETAIL_MESSAGE_KEYS` 本地化渲染 `POST {} → <status> · <文案>: <snippet>`，旧响应无 code 时回退原始 `detail`。
- 7 语 apiduo 语言包新增 13 个详情文案键并更新面板说明为四入口（旧三入口说明键替换）。

## 提交前验证

- Go：`relaykit` 全模块测试（含 `TestRequestConverterRegistryListsSupportedTextConverters` 放行断言、`TestAdvancedCustomValidateClaudeGeminiConverters`）；`go test ./relay/channel/advancedcustom/`（新增 Claude→Gemini 请求/流式 URL/query key 与 Gemini→Claude 请求/`x-api-key`+`anthropic-version` 头测试）；`go test ./controller -run 'TestProbe|TestClassifyProbe'`（四端点、detail_code 分类、Gemini 无模型跳过、保留 audit/SSRF/覆盖语义）；`go test ./router`；`go vet`；`go build ./...`。
- 前端：`advanced-custom-autofill.test.ts` 35 例、组件测试 5 例（含 discouraged 徽标与本地化证据、重探测/未保存编辑）、`advanced-custom.test.ts` 与 `apiduo-locales.test.ts` 共 80 例；`protocol-matrix` + `channels` 全部 63 文件 / 781 例；`typecheck`、`lint`、`oxfmt --check` 全过。
- 合并面：`markercheck` 通过；预算更新为 `485 files / 2429 blocks / 28287 added / 8902 deleted`（relaykit 4 个上游文件与 advancedcustom adaptor/前端上游文件改动均包在 `APIDUO:messages-gemini-converters` 标记块内）。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.421-20261229-032850` |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.421`，单实例重创 **21 s**（03:28:56–03:29:17） |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:7c1fd4d6…` |
| preflight | `OK=44 WARN=0 FAIL=0` |
| 公网 | apiduo.cn / tokenplan.apiduo.cn 均 `version=0.0.421`；部署窗口访问日志无 5xx |

## 线上冒烟（jump PAT）

- `POST /api/channel/72/probe_endpoints` → 四入口均 `native`(400)：chat/responses/messages/gemini；`detail_code` 均为 `endpoint_exists`（rainyun 实际也暴露 Gemini generateContent 路径，返回 `contents is required`）。
- 临时 type-58 渠道（vip 组）保存含 `claude_messages_to_gemini_generate_content` 与 `gemini_generate_content_to_claude_messages` 两条路由的配置 → 创建成功、回读路由与转换器一致；随后 `DELETE /api/channel/76` 成功清理。
- `/api/audit` 最近 `channel.probe_endpoints` 记录 `mode=saved channel_id=72 endpoints={chat:native,gemini:native,messages:native,responses:native}`。

## 未做 / 回滚

- 按用户决定未加模型级探测（A 元数据核对 / B 深度探测 token 请求）。
- 设计原型 `docs/apiduo/advanced-custom-autofill-prototype.html` 仍为三入口稿，未随本版更新。
- jieapi.cn、tokenduo.cn、jieapi.com 未部署；`docs/apiduo/ops-hosts.md` 保留并行会话未提交改动。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.420`；纯代码变更、无数据迁移。注意 0.0.421 之前保存的 `messages↔gemini` 路由仅在 0.0.421+ 可读，回滚后会被校验拒绝（本次仅临时验证后已删除，无存量路由）。
