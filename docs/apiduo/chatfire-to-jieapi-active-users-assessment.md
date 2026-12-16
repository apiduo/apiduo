# api.chatfire.cn 活跃用户迁移到 jieapi.com 成本评估

- 评估时间：2026-12-14 23:45–23:55（只读查询，未改动任何线上数据/配置）
- 目标：存量数据不迁移（17,192 用户 / 12,812 令牌 / 448 渠道 / 362 模型 / 4.29 亿条消费日志均不带），只把少数活跃用户及其调用的模型追加到 jieapi.com（apiduo 0.0.302，core-1）
- 数据来源：
  - rix 主库 `rix`（core-1 MySQL `104.238.221.50:3306`，rix-master 容器使用）
  - rix 日志库 `rix-logs.logs`（core-2 本机 MySQL），筛选 `type=2`（消费日志），窗口 2026-12-07 23:50 → 2026-12-14 23:52（最近 7 天）
  - jieapi.com `jieapi-master`（core-1 MySQL）的 `abilities` / `channels` / `users` / `tokens` / `options`
  - nginx 路由：api.chatfire.cn（core-4 110.42.51.144）→ core-2 `172.93.108.217:8443` → `127.0.0.1:38890` rix-master

## 一、结论

1. **技术迁移成本可控，主要不是账号和令牌量，而是模型缺口、定价对齐和预付余额承接。**
2. **Top 10 活跃用户**（占 7 天消费请求 90.3%、消费金额 86.0%）：
   - 账号：7 个需要新建（其中 3 个在 jieapi.com 已有账号：a37836323 id=7、TUO id=4766、gpt4direct id=282）
   - 令牌：全量 222 个，7 天内实际使用 **144 个**（65%）
   - 模型：调用 88 个，72 个在 jieapi.com 已有可用渠道/能力（按请求覆盖 99.64%，按消费额覆盖 85.7%）；16 个缺失，其中 `kling_video` 是唯一高价值缺口（1,566 次 / $4,194.75，属于 gogogoai），其余 15 个周请求 ≤125
   - 工作量：**约 5–7 人日**（不含余额划转财务对账与客户沟通）
3. **Top 5 活跃用户**（占 7 天请求 81.5%、消费 80.3%）：5 个账号都要新建，8 个活跃令牌（全量 34 个），48 个模型（44 个已具备，缺 4 个，只有 `kling_video` 有意义），**约 2–3 人日**。
4. **Top 20 活跃用户**（96.2% 请求）：14 个新账号，381 个令牌（7 天活跃 191 个），112 个模型（缺 20 个），**约 7–10 人日**。
5. 最大的非技术阻塞：Top 10 在 rix 的剩余余额合计约 **$169,089**（jxjzwh 一人 $110,174，a37836323 $29,721，gogogoai $14,588，gpt4direct $10,687）。是否原额转入 jieapi.com、走什么账务入口，需要业务/财务先定。

## 二、Top 10 活跃用户（7 天消费日志）

| # | rix user_id | 用户名 | 7d 请求 | 24h 请求 | 模型数 | 7d 消费(USD) | jieapi 账号 | 令牌(总/活跃) | rix 余额(USD) |
|---:|---:|---|---:|---:|---:|---:|---|---:|---:|
| 1 | 12120 | jxjzwh | 310,253 | 67,595 | 8 | 22,365.45 | 无 | 13 / 1 | 110,174.35 |
| 2 | 16204 | d23 | 81,791 | 37,632 | 1 | 43.23 | 无 | 1 / 1 | 70.45 |
| 3 | 16071 | x58966073 | 27,734 | 7,964 | 2 | 28.39 | 无 | 3 / 1 | 10.90 |
| 4 | 758 | xyfacai1 | 27,630 | 4,278 | 14 | 436.07 | 无 | 14 / 2 | 1,375.21 |
| 5 | 11191 | gogogoai | 13,231 | 1,995 | 33 | 4,558.74 | 无 | 3 / 3 | 14,588.26 |
| 6 | 417 | TUO | 13,038 | 3,453 | 50 | 1,092.84 | id=4766 | 106 / 86 | 507.87 |
| 7 | 411 | liutj | 12,932 | 1,943 | 29 | 107.10 | 无 | 42 / 28 | 1,953.84 |
| 8 | 1206 | a37836323 | 8,573 | 3,215 | 9 | 323.92 | id=7 | 15 / 3 | 29,720.89 |
| 9 | 587 | gpt4direct | 7,673 | 1,039 | 21 | 420.16 | id=282 | 24 / 18 | 10,687.31 |
| 10 | 12057 | junhong.shang | 7,505 | 620 | 1 | 1.75 | 无 | 1 / 1 | 0.00 |

- 7 天全部消费用户 526 个（24h 内 239 个），总请求 565,104、总消费 $34,153.79；Top10 请求占比 90.3%、消费占比 86.0%。
- 24h 内请求量排序只把 417 TUO 提到第 5、11191 gogogoai 降到第 7，集合不变（Top10 仍为上述 10 人）。
- 3 个已有 jieapi 账号的现状：a37836323（jieapi id=7，`user-a37836323` 专属组，12-14 仍在用，jieapi 余额 $36,948.97）；TUO（id=4766，default，12-11 登录，余额 $35.59）；gpt4direct（id=282，default，最后登录 7-14，基本休眠，余额 $991.27）。他们在 jieapi 的余额与 rix 余额相互独立，不能直接相加。

## 三、模型覆盖

- Top10 去重后调用 88 个模型；按 jieapi 现有"有启用渠道且 ability enabled"的模型名判断：**72 个已可用，16 个缺失**。
- 请求加权覆盖 99.64%；消费额加权覆盖 85.7%，差额几乎全部是 `kling_video`。

缺失的 16 个模型（Top10）：

| 模型 | 7d 请求 | 7d 消费(USD) | 用户 | 处理判断 |
|---|---:|---:|---|---|
| kling_video | 1,566 | 4,194.75 | gogogoai | 必须补渠道；rix 用渠道 #21780（type 104, `http://103.207.68.201:39100/kling`，201 kling）或 #3200（ephone 兜底）；jieapi 现有 Kling Video 渠道 #524 为禁用状态、模型名是 `kling-video-*` |
| qwen3.7-max | 81 | 0.76 | gogogoai | 低量；jieapi 有 7 个禁用/停用渠道记录，可评估启用或放弃 |
| minimax-hailuo-2.3-fast_768p | 67 | 0.06 | TUO | 低量；rix 走异步任务占位渠道，建议不迁/放弃 |
| gemini-3-pro-all | 61 | 1.83 | liutj | 低量，可放弃或后续补 |
| gemini-3.1-flash-lite-image | 17 | 4.61 | TUO | 低量；jieapi 有禁用渠道记录（fish2api-image 等） |
| qwen3.8-flash | 16 | 0.13 | TUO 13 / gogogoai 3 | 低量；rix 自体也从 jieapi.cn 转发，可后续处理 |
| minimax-hailuo-2.3_768p | 7 | 0.01 | TUO | 低量；建议不迁/放弃 |
| minimax-hailuo-01 | 5 | 0.00 | TUO | 低量；建议不迁/放弃 |
| qwen3.8-omni-flash | 4 | 0.23 | gogogoai | 低量，可放弃 |
| gemini-3.1-pro-preview-thinking | 3 | 0.00 | liutj | 低量；jieapi 有 gemini cli 禁用渠道 |
| gpt-image-2-vip | 2 | 0.20 | TUO | 低量；jieapi 有禁用渠道（image-adapter-openai / subdirect） |
| minimax-hailuo-02_768p | 2 | 0.00 | TUO | 低量；建议不迁/放弃 |
| minimax-hailuo-2.3-fast_1080p | 2 | 0.00 | TUO | 低量；建议不迁/放弃 |
| claude-3-7-sonnet-20250219 | 1 | 0.00 | liutj | 低量，可放弃 |
| minimax-hailuo-02_1080p | 1 | 0.00 | TUO | 低量；建议不迁/放弃 |
| minimax-hailuo-2.3_1080p | 1 | 0.00 | TUO | 低量；建议不迁/放弃 |
| **合计** | **1,836** | **$4,202.58** | | `kling_video` 之外仅 270 次 / $7.83 |

说明：常见的高量图片模型（`gemini-3.1-flash-image-preview` 13,670 次、`gemini-3-pro-image-preview` 8,215 次、`doubao-seedream-*` 1,886 次）在 jieapi.com 的 `default` 组已有启用渠道（如 #625 gemini-image、#619 jimeng-image-异步），不属于缺失；它们的问题是 `auto` 组的 AutoGroups 默认不含 `default` 组，配置 auto_groups 时需要把 `default` 显式带上。

Top 5 用户：48 个模型，44 个已覆盖，缺 4 个（`kling_video`、`qwen3.7-max`、`qwen3.8-flash`、`qwen3.8-omni-flash`），除 `kling_video` 外合计 88 次请求。

Top 20 用户：112 个模型，缺 20 个，除 `kling_video` 和 `gemini-3.1-flash-lite-image`（125 次 / $36.6）外仍都是低量长尾。

## 四、分组与定价

### 4.1 分组映射

rix 令牌实际使用 7 种分组：`default`、`china`、`azure`、`openai`、`AnthropicClaude`、`AWSClaude`、`GoogleGemini`。
jieapi.com 有同名或近似的分组：`default`、`cn`、`azure`、`openai`、`anthropic`、`aws`、`google`。但严格一对一映射后，Top10 请求覆盖率只有 **88.2%**：jieapi 的 `default` 组模型偏少（105 个），而 rix 的 `default` 承接了大量新模型/图片模型；`cn`、`azure` 等组基本能对上（多数 100%）。

可行做法（无需改代码，属于配置工作）：给这些用户的令牌设 `group='auto'`，用 `auto_groups` 指定可用组列表（每令牌上限 20 个组，jieapi 当前可用组共 19 个，够用）。jieapi 的 AutoGroups 默认 12 个组不含 `default`，所以要把 `default`、`cn`、`azure`、`openai`、`anthropic`、`aws`、`google`、`enterprise`、`codex`、`grok` 等按用户实际用到的模型补进各令牌的 auto_groups。这样按"任一可用组"覆盖 Top10 模型名可到 99.64%。

### 4.2 定价配置差异

- Top10 已覆盖的 72 个模型中，**26 个在 jieapi 的 `ModelPrice`/`ModelRatio` 里没有显式价格键**（如 `claude-opus-5-5`、`gpt-6.3-astra`、`glm-5.4`、`minimax-m4`、`hy4`、`kimi-k3.1-pro`、`grok-4.6/4.7`、`doubao-seed-2-0-*`、`flux-3-image`、`qwen4-max` 等，需逐个核对/补配）。
- 两端都有价格键的 46 个模型中，**11 个价格不一致**；影响较大的：
  - `gemini-3.1-flash-image-preview`：rix $0.22/次 vs jieapi $0.10/次（请求 13,670）
  - `gpt-5.5`：rix ratio 1.25 vs jieapi 2.5（请求 8,651）
  - `gemini-3-pro-image-preview`：rix $0.25 vs jieapi $0.11（请求 8,215）
  - `deepseek-v4-flash`：rix 1.0 vs jieapi 1.5（请求 3,963）
  - `doubao-seedream-5-0-260128`：$0.22 vs $0.10；`4-5-251128`：$0.25 vs $0.08
  - 另有 `gemini-nano-banana-3`、`qwen3.7-plus`、`gpt-5.6-sol/luna`、`doubao-seedream-4-0` 等
- 这意味着"直接切到 jieapi 现有价格"会改变客户账单和毛利（有升有降）；若要按 rix 价格平移，需要把 rix 的 `ModelPrice`/`ModelRatio` 覆盖写入 jieapi 对应键，并确认是否叠加分组倍率。这是一个业务定价决策 + 约 0.5–1 人日的数据录入/校验。

## 五、账号与令牌

- 密码哈希不兼容：rix 是 bcrypt `$2a$10$`（60 字符），jieapi/apiduo 是 argon2（97 字符），不能直接拷库复用；新建账号需要初始密码/重置链接/后台建号。已有 3 个 jieapi 账号不受影响。
- API Key 格式兼容：两边 `tokens.key` 都是 48 字符（new-api 体系）；理论上可直接迁移活跃令牌的原 key，让客户只改 base_url，或重新生成 key（后者需要客户改配置）。新系统令牌需要按 `auto` + `auto_groups` 重新配置分组。
- jieapi 已有一些历史迁移痕迹：`GroupRatio` 中存在 `tier-cn-0.4`、`tier-cn-0.27`、`tier-google-1.5`、`tier-cc-1.2`、`user-a37836323`、`user-chenwi` 等专属组；a37836323 目前在 jieapi 有多个分模型/分组的活跃令牌（volcengine / cn / grok / kimi / zhipu 等），说明此前已有单用户手工分组迁移先例，但 Top10 里其余 7 人还没有账号。

## 六、工作分解与估算（Top 10）

| 工作项 | 范围 | 估算 |
|---|---|---:|
| 账号建立/核对 | 7 个新号（argon2 密码需重置/初始密码）+ 3 个已有号核对；设定用户组与初始额度 | 0.5 人日 |
| 令牌迁移 | 144 个活跃令牌（如全量 222 个）：沿用 key、group=auto + auto_groups、名称/状态/过期时间；脚本批量 + 抽查 | 1.0 人日 |
| 分组/路由配置 | 7 类 rix 分组 → jieapi 组的 auto_groups 模板、default 组补齐、逐用户验证 | 0.5 人日 |
| 模型渠道补齐 | `kling_video` 新增/切换渠道并实测；其余缺失模型按价值决定启用已有禁用渠道或放弃 | 1.5–2.0 人日 |
| 定价配置 | 26 个缺价模型补键 + 11 个价差模型对齐/定价决策落地 | 0.5–1.0 人日 |
| 联调验收/灰度 | 按用户抽查各分组/代表模型、账单核对、灰度 3–5 人观察 | 1.0–1.5 人日 |
| **合计** | | **5–7 人日** |

- Top 5：约 **2–3 人日**（5 个新号、8 个活跃令牌、48 个模型、只需重点补 `kling_video`）。
- Top 20：约 **7–10 人日**（14 个新号、191 个活跃令牌、112 个模型、20 个缺口）。
- 不包含：余额划转的财务对账/审批、客户通知与切换支持、以及可能新增的专属分组定价设计。

## 七、需要先决策的事项

1. **最终迁移用户名单**：Top 5（81.5% 请求）/ Top 10（90.3%）/ Top 20（96.2%）；其余长尾用户继续留在 rix 或自然流失。
2. **余额如何处理**：Top10 在 rix 剩余约 $169,089。原额转入需要确定走充值/兑换码/人工调账哪种账务入口及审计方式；不转则客户需重新充值，是最大阻力。
3. **定价对齐策略**：按 jieapi 现价、按 rix 价平移、还是只给这批用户单独定价/折扣。
4. **`kling_video` 是否保留**：它是 gogogoai 的高价值模型（$4,195/7 天），也是唯一需要立刻补的渠道；其余缺失模型建议先协商或暂不迁，不阻塞主流程。
5. **Key 策略**：沿用原 48 字符 key（客户只改 base_url）还是重发 key（需要客户改两处）。

## 八、实施记录：jieapi.com 已接入 kling（2026-12-15 00:15）

- 线上 jieapi.com 的 `task_plugins` 里早就存在一个 DB 覆盖版的 `kling` 插件（1.0.6，Tencent TokenHub 专用：`/v1/wand/kling/*`，模型名 `kling-video-*`），会屏蔽仓库自带的官方 Kling 驱动（1.2.0，模型 `kling-v2-5-turbo / kling-v2-6 / kling-v3`，路由 `/kling/v1/videos/...`）。为了不动原有 Tencent Kling（渠道 #524）及其计费，新建独立插件 key `kling201`（上传自仓库 `plugins/tasks/kling/plugin.js` 1.2.0，改 key/name，路由改为 `/kling/v1/videos/{text2video,image2video}` 及其查询路径，去掉 4.0 路由）。当前 `kling201` 1.2.0 = enabled+active，`kling` 1.0.6 保持 active。
- 新渠道 **#672**：type=61（Task Plugin）、`setting.task_plugin_key="kling201"`、base_url `http://103.207.68.201:39100/kling`（= rix 渠道 #21780）、key 复用 rix #21780 的 AKID key、models `kling-v2-5-turbo,kling-v2-6,kling-v3`、group `default`、status=1。rix #21780 实测接受 `${model_name}` 官方名（kling-v2-6 / kling-v3 / kling-v2-5-turbo），上游是 Spring Boot 服务，Google-style OAuth 头不校验但需要 Bearer 透传。
- 定价：`billing_setting.plugin_billing_expr` 新增 `kling201::kling-v2-5-turbo / kling-v2-6 / kling-v3 = tier("base", u("units") * 1)`（$1/Kling credit unit，插件 usageSchema 的 units）；v2.6 pro 5s=2.5 units=$2.5，与 rix 牌价一致；rix 给 gogogoai 的 0.75 专属折扣未复制，v3 官方 units 比 rix 平价高（需业务确认是否单独折扣）。
- 测试（root 临时 token 已删）：`POST /kling/v1/videos/text2video` body `{model_name:"kling-v2-6", prompt, mode:"std", duration:"5", aspect_ratio:"16:9"}` → 200 submitted，task `task_f6mi0uyFGzwEF9dUY0HvtT5IHic6WQ25`（渠道 672，预扣 750000 quota=$1.5），约 2 分钟后 status=succeed，返回腾讯云 COS mp4；期间上游 201 有一次轮询瞬时 I/O error（"vclm.tencentcloudapi.com"），已由 gateway 的 failure 确认机制忽略并最终成功。`/v1/models` 已列出三个 kling 模型。
