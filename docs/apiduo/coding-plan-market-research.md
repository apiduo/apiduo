# Coding Plan 市场调研（2026-12-16）

> 口径：公开网页检索汇总（官方定价页/帮助中心 + codingplan.org 等对比站 + 公开报道），价格与规则变动快，**下单以官方结算页为准**。
> 用途：给 `docs/apiduo/coding-plan-design.md` 与 `coding-plan-prototype.html` 的定价档位、窗口/超额/防滥用设计做市场对照。

---

## 0. 结论先行

1. **计量口径分三派**：按调用次数（火山方舟旧 Coding Plan、腾讯/阿里旧 Coding Plan、百度千帆旧 Coding Plan，均为 ¥40/¥200 同构档）／按积分·Credits 按 token 系数折算（智谱、阿里百炼 Token Plan、腾讯 TokenHub、火山 Agent Plan、小米、Copilot credits）／按月共享池 + 5h 频率（Kimi）。**2026 下半年各云厂普遍从「按次数」迁移到「积分/Token」**：阿里旧 Coding Plan 停售→Token Plan；腾讯旧 Coding Plan 归档→TokenHub Token Plan（1 元=20 积分）；百度千帆 7 月停售→Token Plan 个人版。→ 印证我们方案「quota 为唯一真值、不按次数」。
2. **窗口主流是「短窗 + 长窗」双层**：5h 滚动窗口 + 周（周一重置）最常见的组合；部分再加月额（火山旧 Coding、火山 Agent Plan、Copilot 月度 credits）。取消 5h 窗口是高价档的卖点（Claude Ultra 已验证账户、ChatGPT Pro 100/200/500、MiniMax M4/Scale、小米 MiMo 全档、Kimi 取消周限但保留 5h）。
3. **耗尽处理**：主流是「用尽即停、不转按量/余额」（智谱、Kimi 池、阿里 Credits 429、腾讯月度积分清零、火山 Coding 耗尽即停），辅以**加油包/积分包**（智谱、Kimi 永不过期、MiniMax 1 年有效、阿里 ¥100/20K 30 天）或 **credits 按量续杯**（ChatGPT/Copilot/Claude usage credits）；火山 Agent Plan 可选超额后付费。→ 与我们 `AllowWalletOverflow=false` 一致；可考虑后续加「加油包」。
4. **时间折扣是标配**：智谱非高峰（周一至五 14–18 外）5 折；阿里夜间 Qwen 4 折/DeepSeek 5 折；MiniMax 23:00–09:00 0.5×；小米夜间 0.8×；DeepSeek API 峰谷价（高峰 2×、空闲半价）。→ 我们的草稿里没有，值得补。
5. **并发**：海外与国内官方都**不公布订阅级并发数**，用「建议终端数」（百度 Lite ≤1 / Pro ≤2）或窗口次数间接控并发；阿里 Token Plan 明示 Agent 并发 1–2 / 2–3 / 3–4 / 6–8。→ 我们的显式并发槽位是差异化，但也意味着成本/风控口径要对齐。
6. **模型白名单 = 多模型池可切换**：国内几乎所有 plan 都是「一个订阅里可切多家模型」（GLM、Kimi、DeepSeek、MiniMax、Qwen…），按模型系数扣积分。→ 我们的白名单按前缀划分是对的；高价模型（Opus）用「档位排除 / 系数」两种做法都有。
7. **绑定工具、禁止非交互 API 调用是官方标配条款**（腾讯/百度/智谱都限制仅指定编程工具，腾讯/百度/智谱用专属 key 前缀如 `sk-sp-`、独立 Base URL）；中转站侧的条款也一致禁止共享/转卖/多号规避。→ 我们方案里的专用令牌 + 风控章节可再对标补强（User-Agent / 工具白名单、非交互检测）。
8. **年付折扣与首月钩子**：智谱包年 7 折/包季 8 折；Kimi 包年 8 折；MiniMax 买 10 送 2；海外年付 ~8.3 折（Cursor 年付 10×月付）。云厂统一「首月 ¥7.9 / ¥39.9，次月 5 折，第 3 月原价」限量抢购。→ 我们只有月付，缺年付/首月钩子。
9. **中转/聚合站的玩法更野、更不透明**：按刀（1 元=1 刀再乘分组倍率 0.8–5.0）、周卡/日额月卡/月卡；报道实测「Kimi K3 周卡 5000 请求 19 元」12 次调用就扣 2.6%（一次提问会触发 5–30+ 次模型调用）——按次是最不透明的口径。→ 再次支持 quota 唯一真值。
10. **渠道池隔离**：中转站按货源分组（订阅号池/Kiro/AWS/官方/Pro 号池…），同模型不同池不同倍率；报道称部分站「旗舰组与标准组实际同池」、掺水/注入提示词有实测。→ 我们 `group=coding` 独立池方向正确，但要在运营上保证「池名 = 池实」，成本毛利要可观测。

---

## 1. 海外原厂（个人档，美元/月，税前）

| 产品/档位 | 价格 | 额度机制 | 限流窗口 | 模型范围 |
|---|---|---|---|---|
| Claude Free | $0 | 基本额度 | 5h + 周 | Sonnet/Haiku 5.5，不含 Claude Code |
| Claude Pro | $20（年付 $200 ≈ $17/月） | 5h 为 Free ≥5×，基准 1x | 5h 滚动 + 周 | Opus 5.5 / Sonnet 5.5 / Haiku 5.5；Fable 5.2 需 usage credits |
| Claude Max（原 Max 5x） | $100（仅月付） | 5h 与周均为 Pro 5×；赠 $100/月 API 额度 | 5h + 周 | 全部；Fable 最多占周 50% |
| Claude Ultra（原 Max 20x） | $200（仅月付） | 周为 Pro 10×；赠 $200/月 API 额度 | **已验证账户无 5h 限**，仅周 | 全部；Fable 最多占周 50% |
| Claude Team | Standard $25/席（年 $20）；Premium $125/席（年 $100） | Standard ≈ Pro 1.25×；Premium = Standard 5×（6.25×）；API 额度池上限 $500/月 | 5h + 周（按人头） | 均含 Claude Code；Fable 仅 Premium |
| ChatGPT Free / Go | $0 / $8 | 有限额度 | — | Go 仅桌面端 GPT-6 Luna，不含 Codex Cloud |
| ChatGPT Plus | $20 | 5h + 周；官方估算每 5h 本地消息数：GPT-6.3 Astra 18–150、GPT-6.2 Sol 17–180、GPT-6.1 Terra 35–285、GPT-6 Luna 350–3,000 | 5h + 周 | 全端 Codex + Cloud |
| ChatGPT Pro 100/200/500 | $100 / $200 / $500（仅月付） | Plus 的 10/20/50×（Codex 负责人公开帖口径）；赠等额 API 额度 | **无 5h 限**，仅周 | Pro 500 另有 Ultrafast（Astra/Sol）；Pro 200 仅 Sol 有 Ultrafast |
| ChatGPT Business | Standard $25/席（年 $20）；Premium $125/席（年 $100） | Standard 同 Plus 5h 额度；Premium 更高且无 5h 限 | Standard 5h+周 / Premium 周 | 同 Plus + SSO/管理/可选共享 credits |
| Copilot Pro | $10 | 1,500 AI Credits（1,000 基础 + 500 弹性；1 credit = $0.01） | 月度（每月 1 日 00:00 UTC），不结转 | 可选 Claude/GPT/Gemini 等；补全/Next Edit 不限 |
| Copilot Pro+ | $39 | 7,000 Credits | 月度 | 含 Opus 等高级模型 |
| Copilot Max | $100 | 20,000 Credits | 月度 | Pro+ 全部 + 新模型优先 |
| Copilot Business/Enterprise | $19 / $39 每席 | 每用户 1,900 / 3,900 Credits 进共享池，超额 $0.01/credit | 月度 | 同 Pro+ 档 |
| Cursor（并入 The X Subscription，10/12 起）Free / Plus / Premium / Super / Ultra | $0 / $8 / $30 / $100 / $200（年付 10×月付） | 周池仅含 Grok 4.7/4.6/4.5 + Composer 2.5（Plus 1×、Premium 4×、Super 15×、Ultra 50×）；Claude/GPT/Gemini 一律 API 标价从预付 credit 扣（Premium 起），Plus 不可用 | 每周 | 第三方模型不进池 |
| Cursor legacy | Pro $20 / Pro+ $60 / Ultra $200 / Teams $40、$120 | 两个**月度**池（Cursor Models + Other Models），老用户保留 | 月 | 可用第三方模型 |
| Google Antigravity | Free $0；Google AI Pro $19.99；Ultra 5× $99.99 / 20× $199.99 | Free 周刷；Pro 每 5 小时刷新 | 5h/周 | Gemini 4 Neon/Carbon/Hydrogen + Claude Opus/Sonnet 5.5 |

补充规则：
- Claude：5 小时会话窗口从发出第一条消息开始计时，到点整份恢复；周上限在账号固定星期几/时间重置；触顶有「收尾余量」（Pro 每周期最多一次、Max 每次触顶可用）；订阅无并发配额，Claude Code 客户端参数 `CLAUDE_CODE_MAX_CONCURRENT_SUBAGENTS` 默认 20。
- ChatGPT/Codex：Codex 不单卖，随 ChatGPT 方案；Fast = 2.5×、Ultrafast = 8× 消耗；触顶可买 credits / 即时重置；API Key 路径按 API 价、不含云端功能。
- Copilot：2026-06-01 起由「高级请求次数」改为 AI Credits（按月、1 credit=$0.01）；云端会话每次最长 59 分钟。

---

## 2. 国内厂商 Coding Plan / Token Plan（人民币/月）

| 平台 | 档位与价格 | 额度机制 | 窗口 | 模型 | 备注 |
|---|---|---|---|---|---|
| **智谱 GLM Coding Plan** | 连续包月 Lite ¥118 / Pro ¥538 / Max ¥1,078；包季 8 折（¥94.4/430.4/862.4）；包年 7 折（¥82.6/376.6/754.6） | 积分 = (输入×in + 缓存×cached + 输出×out)/10000；MCP 按次×Output 系数。5h：2,000 / 12,000 / 28,000；周：10,000 / 60,000 / 140,000；**无月上限** | 5h 动态滚动（消耗后 5h 重置）+ 周（下单起 7 天） | GLM-5.4（系数 4.6/1.1/16，1M ctx）、GLM-5.3（6.9/1.7/24）、GLM-5.3-Flash（1.15/0.28/4，限时 5 折至 12/24） | 高峰 = 周一至五 14:00–18:00（UTC+8），非高峰含周末全天 5 折；仅限指定工具；加油包 10K/30K/70K（2 个月有效、月限 3 个）；MCP 1.2 积分/次；团队版 ¥598/¥1,198 每席 |
| **Kimi Code**（月之暗面） | 国内 Go ¥49（不含 Kimi Code）/ Plus ¥99 / Pro ¥199 / Max ¥699 / Ultra ¥1,399；包年 8 折（¥79/159/559/1,119）；国际 Plus $19 / Pro $39 / Max $99 / Ultra $199 | 月度共享池（网页/App/Code/Claw 共用；Agent 倍数 Plus 2× / Pro 4× / Max 14× / Ultra 28×） | **取消周限额**：滚动 5h + 月池 | K3.1 Pro（Plus 256K、Pro 起 1M ctx，仅思考模式）、K3.1 Pro Highspeed（提速 2–3×、耗约 2×）、K2.8 Preview（全档 1M） | 加油包 ¥25 起、永不过期；Max/Ultra 支持 4 Agent 并行；旧 K3/K3-256K 12/18 20:00 下线；适配 Claude Code/Codex |
| **MiniMax M Plan** | Go ¥49 / Explore ¥119 / Build ¥469 / Scale ¥1,299；年付买 10 送 2（¥490/1,190/4,690/12,990） | 周额度池，倍数 1× / 3× / 12× / 33×；无月上限 | 5h + 7 天周（从首次使用起算）；**M4、图片、视频仅扣周池不受 5h 限**；Scale 全模型无 5h 限 | MiniMax M4（1M 多模态）、M3.1 Flash（200+ TPS）、H3 图像/视频（Explore 起）、语音 | MiniMax Code 端内 23:00–09:00 闲时 0.5× 抵扣；API Key 接 Claude Code/Codex/OpenCode；订阅与按量余额隔离；1 年有效积分包兜底；国际 Go $22 / Explore $55 / Build $132 / Scale $200 |
| **阿里云百炼 Token Plan** | 个人 Lite ¥39（20K Cred） / Essential ¥79（45K） / Standard ¥139（80K） / Pro ¥312（200K）；新客首月 5 折（¥19.5/39.5，至 2027/1/1）；团队 ¥150 / ¥550 / ¥1,298 每席 | 月度 Credits；Agent 并发 1–2 / 2–3 / 3–4 / 6–8 | 月度（无 5h/周；夜间折扣） | Qwen4-Max、GLM-5.4、DeepSeek-V4.1-Flash、Qwen3.8-Max/Flash、Wan 3.0 | Credits 耗尽 429 阻断、不自动转按量；增购 ¥100/20K（30 天、最多同时 5 个）；每晚 22:00–08:00 Qwen3.8 4 折、DeepSeek 5 折（Qwen4-Max 不参与）；Standard/Pro 附赠 Harness（搜索/解析/代码解释器）；旧按次 Coding Plan 已停售 |
| **火山方舟 Coding Plan**（旧线） | Lite ¥40 / Pro ¥200（首两月 2.5 折活动 11/08 结束） | **按调用次数**；Lite 1,200/5h、9,000/周、18,000/月；Pro 5×（6,000/45,000/90,000） | 5h / 周（周一 00:00）/ 月（订阅月 1 日）三级 | Doubao-Seed-Evolving/2.1-Pro、GLM-5.4/5.3、Kimi-K3.1-Pro、K2.8-Preview、DeepSeek-V4.1-Flash/V4-Pro（不含 M4） | 多工具共享、耗尽即停不扣余额；独立 Base URL/Key |
| **火山方舟 Agent Plan**（升级线） | Small ¥40（首两月 ¥9.9）/ Medium ¥200（¥49.9）/ Large ¥500 / Max ¥1,000；首两月 2.5 折延至 2027-03-31 | AFP 积分（公式 (输入×系数+输出×系数)/10,000）；5h/周/月：Small 2K/7K/20K、Medium 10K/35K/100K、Large 25K/87.5K/250K、Max 50K/175K/500K；多模态与 Harness 仅受日额（月额一半）与月额 | 5h / 周 / 月 + 日额 | 全四档开放 GLM-5.4（8 折）/K3.1 Pro（5 折）/M4（8 折）/DS V4.1（3 折至 2027-01-31）；含生图 Seedream 5.5、Large 起 Seedance 视频、语音 | 可选超额后付费（Auto/M4/GLM-5.3 等除外）；6 大 Harness（Medium 起含 CUA）；与旧 Coding Plan 独立 Base URL/Key |
| **腾讯云 TokenHub Token Plan** | 通用 Lite ¥39（780 分）/ Standard ¥99（1,980）/ Pro ¥299（5,980）/ Max ¥599（11,980）；混元专属 ¥28（560）/ ¥78（1,560）/ ¥238（4,760）/ ¥468（9,360） | 积分，**1 元 = 20 积分**；月度积分到期清零、用尽即停不转按量 | 月度 | 混元 Hy4/Hy4 flash、GLM-5.4、MiniMax M4、DeepSeek-V4.1-Flash | 同账号最多同时持 1 通用 + 1 Hy 版，共用 1 个 API Key；旧按次 Coding Plan（¥40/¥200，1,200/9,000/18,000 次，`sk-sp-` 专属 Key）已归档 |
| **百度千帆 Coding Plan**（已停售） | 原 Lite ¥40 / Pro ¥200（首月 ¥7.9 / ¥39.9，次月 5 折） | 按次数：Lite 1,200/5h、9,000/周、18,000/月；Pro 5×；5h 滚动、周一 00:00 重置、订阅日重置 | 5h / 周 / 月 | GLM-4.7、DeepSeek-V3.2、Kimi-K2.5、GLM-5、MiniMax-M2.5 等（不含文心） | 并发与档位相关：Lite 建议 ≤1 终端、Pro ≤2 终端；2026-06-25 停续费、07-13 停新购，迁 Token Plan 个人版（第三方整理：Mini ¥9.9/1000 万 Token、Lite ¥40/4200 万、Pro ¥200/2.3 亿、Max ¥600/7 亿，官方页未核到） |
| **小米 MiMo Token Plan** | Lite ¥39 / Standard ¥99 / Pro ¥329 / Max ¥659（另一对比站写 ¥34 起，口径不一） | Credits 41 亿 / 110 亿 / 380 亿 / 820 亿每月；**全档无 5h 与周限**；夜间 00–08 时 0.8× | 月度 | MiMo-V2.6-Pro / Flash / UltraSpeed、TTS/ASR | 未见官方 Claude Code 接入确认（主推 MiMo Claw） |
| **OpenCode Go**（第三方对比站口径） | Go $10 / Go Plus $40 / Teams $20 每人 | 37 款模型共享池；5h 20% / 周 50% / 月 100%；超限仍可用 4 款免费模型 | 5h / 周 / 月 | GLM-5.4、MiniMax M4、Kimi K3.1 Pro、Qwen4 Max、DeepSeek V4.1、Step-5 | 认证兼容 Claude Code / Codex 等 8+ 工具 |
| **DeepSeek** | 无 Coding Plan | 纯按量；API 峰谷定价（高峰周一至五 9–12、14–18 为 2×，空闲半价，周末/节假日全天空闲）；缓存命中输入低至 ¥0.02/M tokens | 无窗口 | V4.1-Flash / V4-Pro | 网上「DeepSeek Coding Plan ~50 元起」为不实内容；各家套餐里的 DeepSeek 来自第三方平台 |
| **iFlow 心流** | CLI 个人永久免费 | 无限量，但**并发限 1**（超出发 429） | — | Qwen3-Coder、Kimi K2、DeepSeek V3.2、GLM-4.6（旧版本口径） | 社区流传的周/月套餐与「京东云 Coding Plan」属社区/第三方合作，不是 iFlow 官方产品；京东云 Coding Plan Lite 首购 ¥7.9 / 原价 ¥40，Pro ¥39.9 / ¥200，用量同 ¥40/¥200 云厂同构档 |

---

## 3. 第三方中转 / 聚合网关的 coding plan 玩法

- **三种计量**：
  1. **按刀**（最普遍）：1 元 = 1 刀额度，再乘分组倍率（0.8× 国产模型 / 1.0× 编程专线 / 1.5× 企业级 / 2.0× 全模型池 / 3.5× 优质通道 / 5.0× 原厂直连等）。名义汇率 × 模型倍率 × 分组倍率，真实折扣 14%–77% 游走。
  2. **按请求数**：如「Kimi K3 周卡 5000 请求 ¥19」；实测 12 次调用扣 2.6% 额度（一次提问触发多次模型调用）。
  3. **按积分/Credits**：如「1000 积分 ¥9.9，每 1 万 Token 扣 1 积分」。
- **卡种**：周卡（7 天总配额，如 700/1400 刀）；日额月卡（30 天，每日 100/200/400/800 刀）；月卡总额（7000 刀/30 天）；订阅制（额度、周期、重置周期组合；到期不自动续订；限购含已过期订阅）。
- **并发/限速**：网关按用户/分组/Key/模型/RPM/并发/日消耗多维限流；未命中分组规则按用户计数、命中按「用户+分组」；按令牌不按 IP；每用户 Key 数上限；超限 429。
- **防滥用条款**：禁止共享/出租/转售/公开/批量分发 Key 与套餐；禁止多号/多 Key/代理池/脚本轮询规避限额；禁止把套餐包装成自有服务对外销售；处置阶梯为软告警→限流降级→临时冻结/二次验证→永久封禁；注册环节用邮箱验证/邀请码/Turnstile。
- **渠道池**：按货源分池（Claude：订阅号池倍率中位数 1.2、Kiro 0.3、AWS 1.081、官方 1.0；GPT：Pro 号池 0.2、Plus 号池 0.11、Team 0.253、Azure 1.5）；同一模型挂多渠道按优先级+权重重试；不同池不同分组不同倍率。报道指出分组名只是站方自述，存在同池不同名、掺水、注入提示词等问题。
- **货源档位与毛利**（AI 产品榜口径）：正规代理七折拿九折卖（毛利 ~22%）；大厂余量三折拿五折卖（~40%）；订阅拆卖不到一折拿五折卖（~84%）；逆向/号池成本趋零（80–100%）。风险与价格反向。

---

## 4. 对 apiduo Coding Plan 方案的对照与可借鉴项

| 市场事实 | 对 `coding-plan-design.md` 的含义 |
|---|---|
| 云厂旧档统一为 ¥40/¥200（Pro = Lite 5×，Lite 1,200 次/5h、18,000 次/月） | 我们 Lite ¥39 / Pro ¥99 / Max ¥199 处在「入门同价、中高档更细分」的位置；Pro ¥99 与 Kimi/腾讯/MiniMax 同带，但比智谱 Lite ¥118 低 |
| 智谱 5h:周 = 1:5；火山旧/腾讯/阿里 1:7.5；火山 Agent 1:3.5 | 我们 1:4（Lite）/ 1:3.75（Pro）/ 1:3.3（Max）在区间内；另有月总额兜底，可保留 |
| 非高峰折扣、夜间折扣是标配 | 建议 P1/P2 增补「非高峰 0.5× 抵扣」策略（复用折扣引擎，不改配额口径），也是廉价获客点 |
| 年付（7–8 折 / 买 10 送 2）与首月钩子 | 建议加年付价与首月特惠（限量/限新客），原型/方案需要留字段 |
| 加油包 / 积分包 / credits 续杯 | P2 可做「一次性加油包（不可退、有有效期）」；核心仍是「用尽即停不转余额」 |
| 阿里明示 Agent 并发 1–2 / 2–3 / 3–4 / 6–8；百度「建议终端数」 | 我们的显式并发槽位（2/4/8）与市场一致，可继续保留；对外文案可写「并发/终端建议」 |
| 模型白名单且一家多模型（可切换） | 我们按前缀白名单可行；建议把「系数 × 模型」写入定价文档（智谱/火山都是系数制），便于解释贵模型耗得更快 |
| 官方限定工具、专属 key 前缀（`sk-sp-`）、独立 Base URL、禁止脚本 | 专用令牌 + `group=coding` 对应；可加「仅允许交互式编码工具」的检测/条款（User-Agent、请求形状）与风控处置阶梯 |
| 中转站按次不透明被实测打脸 | 坚持 quota 唯一真值、公开换算与用量面板（原型已体现） |
| 渠道池名实不一的风险 | `group=coding` 池必须有成本/成功率监控；`pricing-and-group-design.md` 的 P2 成本层是前提 |
| 海外「无 5h 限」只在高价档（Claude Ultra、ChatGPT Pro、MiniMax Scale、小米全档） | 可作为 Max 档的可见卖点（去掉 5h 窗口或大幅放宽），但要用真实成本率验证 |

---

## 5. 数据冲突与可信度说明

- 第三方对比站之间互相打架：TokenPlanLink 仍把腾讯云 Lite ¥40/Pro ¥200、百度千帆 ¥40/¥49.9、智谱「首月 ¥9.9 限时」当在售价展示，而官方文档/公告已为旧档停售或改价（腾讯改 TokenHub 积分制、百度 7/13 停购、智谱官方连续包月 ¥118 起）。**以厂商官方文档为准**。
- 智谱有老用户保留旧价（2026-07-30 前订阅的 V1/V2 档不受新积分制影响）。
- 小米 MiMo 起步价一处写 ¥39、一处写 ¥34，未核实到官方页。
- 海外价格含 2026 年 10–11 月的改名/改名后新档（Claude Max/Ultra、ChatGPT Pro 100/200/500、Cursor→The X Subscription、Cursor 11/30 更名 Grok Build），部分倍数为负责人公开帖口径而非官方定价页印文。
- 中转站价格与倍率为公开报道与站点文档汇总，平台政策变动频繁。

---

## 6. 参考来源（节选）

- Anthropic 支持中心：在 Pro、Max 或 Ultra 计划中使用 Claude Code；Max、Ultra 和 Team 计划的每月 API 额度
- OpenAI：Codex Pricing（developers.openai.com/codex/pricing）；About ChatGPT Pro tiers（help.openai.com）
- GitHub Docs：GitHub Copilot 计划；个人基于使用情况的计费；Copilot 云代理限制
- Cursor / Grok：Pricing and plans（cursor.com/help）；The X Subscription 说明；continuumcode.ai / techunbloated.com 的 2026-11 核对稿
- 智谱 AI 开放文档：GLM Coding Plan 套餐概览（docs.bigmodel.cn/cn/coding-plan/overview）
- 阿里云百炼：Coding Plan 概述（docs.bailian.console.aliyun.com）；codingplan.org/plans/aliyun
- 腾讯云：Coding Plan 概述（cloud.tencent.com/document/product/1616/128947）；TokenHub Token Plan（codingplan.org/plans/tencentcloud）
- 百度智能云：Coding Plan 文档（cloud.baidu.com/doc/qianfan/s/imlg0beiu）；Token Plan 上线及 Coding Plan 停售公告
- 火山引擎方舟：codingplan.org/plans/volcengine-agent；/plans/volcengine
- Kimi：codingplan.org/plans/kimi；MiniMax：codingplan.org/plans/minimax；MiMo：codingplan.org 首页
- 中转生态：36kr《Token黄牛倒卖掺水的算力》；证券时报《C端Token中转市场乱象调查》；腾讯云开发者社区《AI中转站的三个世界》；DeeDee Pulse 渠道分组统计；AI 产品榜 730 家中转站报告；4sAPI 分组倍率文档
