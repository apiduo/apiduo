# 登录页文案可配置：主 Slogan / 副标题 / 域名胶囊按站点个性化（2026-12-18）

不同域名与实例需要不同的登录页文案（例如 aapi.cn 用「一个 API，就是 AAPI」，其他实例可换自己的口号），因此把登录页三段文案接入站点级「界面模板」配置：与站点模板同一入口、同一份批量保存、同一份公开快照，空值回落内置多语言默认。

## 一、配置项（`apiduo_appearance_setting.login_*`）

| 选项键 | 含义 | 默认（留空时） | 校验 / 归一化 |
|---|---|---|---|
| `login_slogan` | 主 Slogan（渐变大标题） | i18n `All models, one direct API`（zh 万模归一，API 直达） | ≤ 60 runes，折叠空白，禁换行/制表符 |
| `login_subtitle` | 副标题 | i18n `Multi-provider, multi-channel, multi-model aggregation` | ≤ 120 runes，同上 |
| `login_domain_slogan` | 域名胶囊短句 | i18n `One API, that's AAPI`（zh 一个 API，就是 AAPI） | ≤ 60 runes，同上 |
| `login_domain` | 胶囊右侧域名标签 | `aapi.cn` | ≤ 64 runes，同上 |
| `login_domain_url` | 胶囊跳转链接（可选） | 空（标签形如域名时自动 `https://<域名>`） | 必须 http(s) 或留空，非法清空 |
| `login_domain_enabled` | 显示域名胶囊 | `true` | 布尔；`false` 隐藏整行胶囊（短句 + 域名） |

- 文案属于站点内容而非装饰：`apiduo_appearance_setting.enabled=false` 关闭外观特效时，6 个字段仍随 `/api/appearance` 快照下发（与 `template` 同理）。
- 语义：填写后**所有语言**显示同一段文字（全站统一文案）；清空后各语言恢复各自内置翻译。

## 二、实现

### 后端（Go）

- `setting/system_setting/apiduo_appearance.go`
  - `ApiduoAppearanceSetting` / `ApiduoAppearanceSnapshot` 新增 6 字段（json 同选项后缀）。
  - 上限常量 `ApiduoLoginSloganMaxRunes`(60) / `ApiduoLoginSubtitleMaxRunes`(120) / `ApiduoLoginDomainSloganMaxRunes`(60) / `ApiduoLoginDomainMaxRunes`(64)。
  - `Normalize()` 调 `normalizeApiduoLoginText`（`strings.Fields` 折叠空白 + rune 截断）与 `normalizeApiduoLoginURL`（仅保留 http/https），幂等；默认 `LoginDomainEnabled: true`，`LoginSlogan` 等默认空串。
  - `Snapshot()` 在 Enabled=true / false 两个分支都带上 6 个字段。
- `model/apiduo_option_validate.go`
  - 6 个键加入 `apiduoOptionKeys` 白名单；`ValidateApiduoOptionValue` 新增 `apiduoValidateLoginCopy`（上限表 `apiduoLoginCopyLimits` 与后端常量同源，禁 `\r\n\t`，中文报错）与 `login_domain_url` 的 http(s) 校验；`login_domain_enabled` 走既有布尔分支。
- 测试：`setting/system_setting/apiduo_appearance_test.go` 新增 `TestApiduoAppearanceLoginCopyNormalizes`、`…SurvivesDisabled`、`…DomainEnabledDefaultsOn`；`model/apiduo_option_validate_test.go` ok 列表 +8 项、bad 列表 +7 项（61 runes、121 runes、换行、65 字符域名、`javascript:`、无 scheme、`yes`）。

### 前端（React / TS）

- 新文件 `web/src/features/apiduo-login/slogan.ts`
  - `APIDUO_LOGIN_SLOGAN`：内置默认（3 个 i18n key + 域名 `aapi.cn`）。
  - `resolveLoginSlogan(appearance, defaults)`：服务端覆盖优先、空值回落默认；`login_domain_enabled === false` 时 `badge: null`；缺字段的旧服务端按默认处理；trim 后再判空。
  - `normalizeDomainHref()`：只接受绝对 http(s) URL（拒绝 `javascript:` / 相对路径）。
  - `resolveDomainHref(label, url)`：显式链接优先 → 标签匹配域名正则（`aapi.cn`、`api.example.com:8443`、`aapi.cn/docs`）自动 `https://<label>` → 否则无链接，渲染为 `<span>` 而非空锚点。
- `web/src/features/apiduo-login/index.tsx`
  - `ApiduoSignIn` 通过共享的 `apiduoAppearanceQueryOptions`（与根路由 `ApiduoSiteTemplate` 同一个 `['apiduo-appearance']` 缓存项，不新增请求）读配置，经 `resolveLoginSlogan` 渲染 `h1.al-grad`、`p.al-lede` 与 `p.al-aapi`（`a` 或 `span.al-aapi__domain`，保留 `target=_blank rel=noopener noreferrer`）。
- `web/src/features/apiduo-login/skins.css`：域名 hover 规则收窄为 `a.al-aapi__domain:hover`（纯文本 span 不再有 hover 变色）。
- 配置模型：`apiduo-appearance/types.ts`（`ApiduoAppearance` 新增 6 字段）、`context.ts`（默认值）、`presets.ts`（`presetToAppearance` 补默认，选外观预设不影响文案）；`system-settings/types.ts` 与 `system-settings/site/index.tsx` 的 `APIDUO:appearance` 块内各补 6 行。
- 设置页：`system-settings/integrations/appearance-settings-section.tsx`
  - `DEFAULT_APPEARANCE` / `buildState` / `onSave` 差异提交接线 6 字段；`applyPreset` 保留文案字段不覆盖。
  - 模板卡片下新增「登录页文案」区块：主 Slogan、副标题、显示域名胶囊开关、域名 Slogan、域名标签、域名链接（`sm:grid-cols-2`，占位符即内置默认值；关闭胶囊时禁用域名相关输入）。
  - 7 个 `web/src/i18n/apiduo/*.json` 各补 13 个键（区块标题/说明、字段标签与帮助、开关及说明；en 为源串，zh / zh-TW / fr / ru / ja / vi 全翻译）。
- 测试：新文件 `web/src/features/apiduo-login/__tests__/slogan.test.ts`（6 + 11 例）；`apiduo-glow.test.tsx` / `site-template.test.tsx` 的 fixture 补齐 6 字段。

> 上游挂接仅 2 个文件在既有 `APIDUO:appearance` 块内各 +6 行；`.apiduo/merge-budget.txt` 追加说明并把 added 17269→17281（346 / 1234 / 17281 / 5504）。

## 三、验证

| 项目 | 结果 |
|---|---|
| `go test ./setting/system_setting ./model -run 'TestApiduoAppearance\|TestValidateApiduoOptionValue\|TestOptionKeyWritableRejectsUnknown\|TestApiduoTemplates'` | 通过 |
| `bun run typecheck` | 0 错（1,847 文件 / 2 projects） |
| `oxlint`（login index / slogan / slogan.test / appearance-settings-section） | 0 warnings / 0 errors |
| `oxfmt --check`（改动文件） | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts src/features/apiduo-appearance` | 7 文件 61 例全过 |
| `vitest run src/features/system-settings/integrations` | 3 文件 22 例全过 |
| `go run ./tools/markercheck` + `-cost` | 通过（346 / 1234 / 17281 / 5504） |
| `git diff --check` | 无输出 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功，`/api/appearance` 返回 6 个新字段 |

### 浏览器实测（bsk，`localhost:39047`，1440×723；测后已恢复默认并退出登录）

1. **默认状态（未配置）**：匿名 `/sign-in` 显示 `万模归一，API 直达` / `多供应商 · 多渠道 · 多模型聚合` / `一个 API，就是 AAPI` + `aapi.cn` 外链。
2. **设置页**：root 登录 → `/system-settings/site/appearance`，模板卡片下方出现「登录页文案」区块（4 输入框 + 开关，占位符为内置默认）；截图 `settings-copy-block.png`。
3. **保存自定义文案**：填 `万模归一 · 自建站点` / `自建实例的副标题` / `一个 API，就是 AAPI` / `api.example.com`，链接留空 → 保存成功 → `/api/appearance` 返回对应 6 字段；退出登录后匿名登录页显示自定义主/副标题与胶囊，域名自动链接 `https://api.example.com`（VOM `link "api.example.com" [→ api.example.com]`）；截图 `copy-custom-1440.png`。再次进入设置页表单回填已保存值。
4. **关闭域名胶囊**：关闭「显示域名胶囊」后域名相关输入禁用，保存 → `login_domain_enabled:false` → 匿名登录页只剩自定义主/副标题，胶囊整行消失。
5. **恢复默认**：重新打开开关、清空 4 个输入框并保存 → `/api/appearance` 6 字段为空 + `login_domain_enabled:true` → 匿名登录页回到内置默认文案（`copy-restored-default-1440.png`）；随后退出登录并关闭浏览器会话。

截图目录：`docs/apiduo/visual-login-copy-config-2026-12-18/`（`settings-copy-block.png`、`copy-custom-1440.png`、`copy-restored-default-1440.png`）。

## 四、说明 / 未验证

- 文案不随语言切换：一旦填写，任何界面语言都显示同一段文字（这是「按站点个性化」的预期语义）；清空即恢复多语言默认。
- 输入框 `maxLength` 与后端 rune 上限一致（中文 60 字、英文 60 字符）；服务端直接写非法值会被校验拒绝或归一化。
- 其他模板（glass / tech-aurora 等）下文案与胶囊沿用同一 `--al-*` 映射，本轮未逐套重截；实际布局与 classic 相同。
- 「按域名自动切文案」已在本轮后续（见第五节「按域名映射文案」）实现：`login_domain_rules` 按 `window.location.hostname` 精确/通配覆盖站点级文案。

## 五、按域名映射文案（`login_domain_rules`，05:00 追加）

同一实例被多个域名访问时，按 `window.location.hostname` 覆盖登录页文案。

### 数据结构

`apiduo_appearance_setting.login_domain_rules` 存 JSON 数组字符串，`/api/appearance` 返回归一化后的数组：

```json
[
  { "host": "aapi.cn", "slogan": "万模归一，API 直达", "domain_slogan": "一个 API，就是 AAPI", "domain_label": "aapi.cn" },
  { "host": "127.0.0.1", "slogan": "万模归一 · IP 直达", "domain_enabled": false }
]
```

| 字段 | 含义 |
|---|---|
| `host` | 主机名，精确（`aapi.cn`）或子域通配（`*.example.com`）；大小写、协议、端口、路径、尾点在归一化时去除 |
| `slogan` / `subtitle` / `domain_slogan` / `domain_label` / `domain_url` | 可选覆盖，空 = 继承站点级 `login_*`（再空 = 内置多语言默认） |
| `domain_enabled` | 可选布尔；缺省继承站点开关，显式 true / false 只对该主机生效 |

### 匹配与继承语义（`features/apiduo-login/slogan.ts`）

- 精确主机优先于通配；多条通配命中取最长后缀；`*.example.com` 只匹配子域，不匹配裸域 `example.com`。
- 规则只覆盖 `domain_label` 而未配 `domain_url` 时，不继承站点级链接（避免新标签指向旧站点 URL），改为按新标签自动派生 `https://<label>` 或纯文本。
- 非法/非数组规则被忽略并逐级回落，不抛错。

### 后端

- `setting/system_setting/apiduo_appearance.go`：`ApiduoLoginDomainRule` 类型、上限 `ApiduoLoginRulesMax=50` / `ApiduoLoginRuleHostMaxRunes=253`；`Normalize` 经 `normalizeApiduoLoginRulesRaw` 写回规范紧凑 JSON（坏 JSON 清空、非法主机丢弃、重复 host 仅留首条、文案归一化）；`ParseApiduoLoginDomainRules` 供快照交付；`Snapshot` 的 enabled=true / false 两个分支都带 `login_domain_rules` 数组。
- `model/apiduo_option_validate.go`：键加入白名单；`apiduoValidateLoginDomainRules` 用 `DisallowUnknownFields` 解码（拒绝 `slogn` 之类拼错字段、非数组/`null`、尾部多余内容），校验 ≤32KB、≤50 条、host 合法且不重复、文案上限/禁换行、`domain_url` 仅 http(s)、`domain_enabled` 必须布尔，报错带序号。

### 前端

- `apiduo-appearance/types.ts`：`ApiduoLoginDomainRule` 类型 + `ApiduoAppearance.login_domain_rules`；`context.ts` / `presets.ts` 默认 `[]`。
- `apiduo-login/slogan.ts`：`normalizeHostname` / `normalizeRuleHost` / `matchDomainRule` / `resolveLoginSlogan(appearance, defaults, hostname)`。
- `apiduo-login/index.tsx`：传入 `window.location.hostname`；底部遥测改为 `POST /v1/chat/completions · /v1/images/generations`（移除了 `/v1/video/generations`）。
- 设置页 `appearance-settings-section.tsx`：「登录页文案」下新增「域名映射」区块：`parseDomainRules` / `serializeDomainRules`（剔除空键、trim）、每条规则卡片（主机名、域名胶囊三态按钮 继承/显示胶囊/隐藏胶囊、主 Slogan、副标题、域名 Slogan、域名标签、域名链接、移除）、添加按钮（上限 50）；规则对象带浏览器内稳定 `key`；保存仅提交变动字段，空数组提交 `''`。
- 7 个 `i18n/apiduo/*.json` 各补 10 个键（域名映射标题/说明、添加、空态、主机名、域名胶囊、继承/显示胶囊/隐藏胶囊、继承站点设置）。
- 上游挂接：`system-settings/types.ts` 与 `site/index.tsx` 既有 `APIDUO:appearance` 块内各 +1 行；`.apiduo/merge-budget.txt` 追加说明，added 17281→17283（346 / 1234 / 17283 / 5504）。

### 验证（本轮追加）

| 项目 | 结果 |
|---|---|
| `go test ./setting/system_setting ./model -run 'TestApiduoAppearance\|TestApiduoLogin\|TestValidateApiduoOptionValue\|TestOptionKeyWritableRejectsUnknown\|TestApiduoTemplates'` | 通过（新增 `TestApiduoLoginDomainRulesNormalize/CapsAndDegrades/SurviveDisabledAndSnapshot`、`TestApiduoLoginRuleHostNormalization` 与 option validate ok/bad 用例） |
| `bun run typecheck` | 0 错（1,847 文件） |
| `oxlint`（login index / slogan / slogan.test / appearance-settings-section） | 0 warnings / 0 errors |
| `oxfmt --check` | 通过 |
| `vitest run src/features/apiduo-login src/i18n/__tests__/apiduo-locales.test.ts src/features/apiduo-appearance src/features/system-settings/integrations` | 10 文件 99 例全过（slogan.test 新增 per-hostname rules 8 例） |
| `go run ./tools/markercheck` | 我方两个挂接文件在既有块内 +2 行已登记预算；当前仓库 `markercheck` 因并发会话在途上游改动暂报超预算（非本次改动） |
| `git diff --check` | 无输出 |
| `bun run build` + linux/arm64 二进制 + 本地容器重建 | 成功 |

### 浏览器实测（bsk，`localhost:39047`，1440×900；测后已清空规则并退出登录）

1. **默认遥测**：匿名 `/sign-in` 页面底部 `POST /v1/chat/completions · /v1/images/generations · 200 · SSE · CH·01 CH·02 CH·03`，`document.body.innerText` 不再包含 `/v1/video/generations`（`default-telemetry-1440.png`）。
2. **设置页**：root 登录 → `/system-settings/site/appearance`，登录页文案下方「域名映射」空态显示「暂无域名映射规则。」+「添加域名规则」按钮（`settings-empty-1440.png`）。
3. **添加两条规则并保存**：`localhost`（主 Slogan `万模归一 · 本机实例`、副标题 `本地测试实例`、域名 Slogan `一个 API，就是 AAPI`、域名标签 `aapi.cn`、胶囊继承）；`127.0.0.1`（主 Slogan `万模归一 · IP 直达`、胶囊选「隐藏胶囊」）。保存后 `/api/appearance.login_domain_rules` 返回两条归一化规则（`settings-rules-filled-1440.png`）。
4. **localhost 命中**：退出登录后匿名访问 `http://localhost:39047/sign-in`：标题「万模归一 · 本机实例」、副标题「本地测试实例」、胶囊「一个 API，就是 AAPI | aapi.cn」且 `href=https://aapi.cn`（`rule-localhost-1440.png`）。
5. **127.0.0.1 命中**：匿名访问 `http://127.0.0.1:39047/sign-in`：标题「万模归一 · IP 直达」、副标题回落内置默认「多供应商 · 多渠道 · 多模型聚合」、无胶囊（`rule-127-0-0-1-1440.png`）。
6. **回填与清空**：重新登录设置页，两条规则卡片回填正确（三态按钮分别为「继承」与「隐藏胶囊」aria-pressed）；逐个点「移除」后保存 → `login_domain_rules: []`、其余 `login_*` 为空；匿名访问 `localhost` 登录页恢复默认主 Slogan 与 `aapi.cn` 胶囊（`restored-default-1440.png`）。随后退出登录并关闭浏览器会话。

截图目录：`docs/apiduo/visual-login-domain-rules-2026-12-18/`（6 张）。

### 说明 / 未验证

- 通配 `*.example.com` 与最长后缀优先级由前端单测覆盖，浏览器实测受限于本机可访问主机名只验证了精确匹配（`localhost` / `127.0.0.1`）。
- 规则按浏览器 `window.location.hostname` 判定，不读 `X-Forwarded-Host`；反向代理改写的 Host 与地址栏一致时行为符合预期。
- `127.0.0.1` 匿名测试前沿用并登出了该主机上历史测试遗留的 root cookie；`localhost` 与 `127.0.0.1` 的会话 cookie 互不影响。
