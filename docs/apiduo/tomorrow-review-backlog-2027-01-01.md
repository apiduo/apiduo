# 独立站矩阵上线后 · 明日复核与拍板清单（2027-01-01 凌晨整理）

> **整理原则**：所有能在今晚落地的工程、部署、证书、DNS、账本隔离、测试均已直接做完并上线，**没有任何一项因为等本清单而阻塞**。
> 下面列出的全部是需要**你在明天拍板或登录第三方后台/控制台操作**的事项（我无法或不应该代你拿密钥/点商户白名单/决定烧钱扩容的）。每项均给出：现状证据、影响、已做好的兜底、明天怎么一键解决。

---

## 一、🔴 P0：支付通道（直接影响全站收款，含主站与 WorkBuddy 积分站）

### 1.1 dulupay（易支付，商户号 `pid=1931`）**所有域名均未过白名单**

- **已实测证据（2027-01-01 00:22 与 00:27，两次独立验证）**：
  - 请求 `https://api.dulupay.com/submit.php`（网页收银台跳转）：
    - `return_url`/`notify_url` 用 `future.apiduo.cn` → HTTP 200 页面报：`【future.apiduo.cn】该域名不可发起支付，原因：域名没过白，请前往支付平台授权支付域名`（签名 MD5 已通过平台校验，不是签名问题）。
    - 换成主站 `https://apiduo.cn`（return 和 notify 都换成 `apiduo.cn`）→ 同样报 `【apiduo.cn】域名没过白`。
    - 组合验证（`return_url` 用 `future` + `notify_url` 用 `apiduo.cn` 以及反过来）→ 平台要求 **`return_url` 与 `notify_url` 两个域名都必须过白**。
  - 请求 `https://api.dulupay.com/mapi.php`（服务端 API 下单，**这也是网关主站和 `workbuddy.apiduo.cn` 走的接口**）：
    - `future.apiduo.cn`（alipay / wxpay）→ `{"code":-1,"msg":"【future.apiduo.cn】该域名不可发起支付，原因：域名没过白..."}`
    - `image.apiduo.cn`（alipay / wxpay）→ 同样返回 `code:-1`。
  - 网关 MySQL `top_ups` 表：历史上仅有 2 条 `status=pending` 的支付宝测试单（`1797837555`、`1797837930`），**0 笔成功支付记录**。
- **影响范围（重要！不止新站）**：
  - 我们昨晚建的 `image / future / video.apiduo.cn` 易支付收银台目前不可用。
  - **网关主站 `apiduo.cn`、Token Plan 站 `tokenplan.apiduo.cn`、WorkBuddy 积分站 `workbuddy.apiduo.cn` 的易支付在线充值目前同样无法拉起收银台**（它们下单时生成的 `notify_url`/`return_url` 都是 `*.apiduo.cn` 域名）。
  - 网关未配置 Stripe（`StripeApiKey` 空）、Creem（`CreemApiKey` 空）、Waffo 等任何其它线上支付商户密钥。目前所有站实际唯一可收款的方式是**卡密兑换**。
- **今晚已做的兜底（未阻塞）**：
  - 所有 Studio BFF 站（图片、未来、视频及新上的各垂直站）都已内置完整的易支付客户端（`server/epay.mjs`，MD5 签名与 go-epay 字节级对齐、回调验签 + 金额到分校验 + pid 校验 + 订单快照 + `pending→paid` 原子幂等入账，13 项安全单测全过）。
  - **但只有 `.env` 里同时配置了非空 `EPAY_PID` 与 `EPAY_KEY` 时，前端才会渲染「在线购买（支付宝/微信）」按钮**。当前生产 `.env` 已全部移除 `EPAY_*`，线上只展示真实可用的「卡密充值」，**没有任何假支付按钮**。
- **明天你需要做的（二选一或都做）**：
  1. 登录 **dulupay 商户后台 → 支付域名白名单（域名授权）**，把以下域名加白：
     - 核心三站：`apiduo.cn`、`tokenplan.apiduo.cn`、`workbuddy.apiduo.cn`（一加白，网关主站与积分站在线支付立刻恢复可用！）
     - Studio 独立站：`image.apiduo.cn`、`future.apiduo.cn`、`video.apiduo.cn`，以及今晚新上的站域名（`translate / search / write / marketing / canvas / audio.apiduo.cn`，`music / 3d` 暂不用）。
  2. 若希望在线支付**回调不被原域名卡白名单**，也可以只把 `return_url` 用本站域名（前提仍须过白），或告诉我你已加白的域名列表，我来改 `return_url` 中转。
  3. 加白完成后，**让我执行一键开启脚本即可**（我已写好，从网关 options 表安全注入 `EPAY_PID/EPAY_KEY` 到各站 `.env`（600 权限）并 `docker compose up -d --force-recreate`）：
     ```bash
     # 届时直接对 WorkBuddy 说「域名加白了，开启三站在线支付」即可，我会自动完成：
     # 1) 向 dulupay 预检下单确认不再返回域名没过白；2) 注入密钥；3) 重建容器；4) 跑一笔真实小额回调安全验证
     ```
- **安全红线提醒**：切勿在 `dulupay` 未过白的情况下先把 `EPAY_PID/EPAY_KEY` 写进 `.env`，否则前端会亮出「在线购买」按钮但点了报错「域名没过白」，影响真实用户体验。

### 1.2 生产采购钱包余额偏低（$49.74）+ 各垂直站是否共用一个采购钱包

- **现状**：生产独立站当前共用的上游采购账号 `studio_image_bff_prod`（网关 uid `262731`，令牌 id `196881`）钱包可用额度 **$49.74**（`group=default`，令牌 `unlimited_quota=1` 但扣用户钱包）。
- **影响**：上线多个垂直站后，文本/视频/图片/搜索请求都会消耗这个钱包；若按视频与图片一起烧，$49.74 只够大约 **650 秒海螺 768P 视频** 或 **3000 张 Seedream Flash 图**。余额耗尽时上游会返回 403/余额不足，BFF 会自动 100% 退还用户预扣，但用户会出不了片。
- **已做的保护**：BFF 遇到上游失败**全额自动退款**、不会白扣用户额度；网关侧我**没有改动**（因为另一会话正在对 `apiduo-cn` 发版，当前已是 `0.0.454`）。
- **明天建议拍板**：
  - 是否给 `studio_image_bff_prod`（或新建 `studio_matrix_bff_prod` 专用于文本/配音/营销站，与图片站采购账号隔离核算 COGS）**充值/划拨钱包额度**（建议先拨 ¥500–1000 等值 USD 并开启网关低余额告警）？
  - 是否需要按站分设独立采购子账号（方便精确算每个独立站的现金流与利润率）？需要的话我可以直接建 `studio_<site>_prod` 一组账号并在 MySQL 分配初始配额，不碰 Go 代码。

---

## 二、🟠 P1：音乐站（`music.apiduo.cn`）与 3D 站（`3d.apiduo.cn`）的上游供给

### 2.1 当前上游完全没有音乐生成与 3D 生成模型契约

- **已核实证据**：
  - 网关模型目录（`/api/apiduo/model-catalog`）102 个模型中 operation 分布为：`video.ark.create`（19）、`chat.completions`（58）、`images.generate`（30）、`gemini.generate`（1）、`tools.search`（1）、`tools.fetch`（1）、`responses.create`（1），**没有任何 `audio/speech`、Suno/music 或 3D 契约**。
  - 网关 MySQL `abilities` + `channels`（`status=1`）无任何 Suno / music / tts / tripo / meshy 启用模型；主库 `models` 中仅有两个 `text,audio` 标记的 omni 模型（见 §2.2）。
  - 扫描了堡垒机（jump）下全部 19 台下游服务器的运行容器：没有任何音乐生成或 3D 生成服务（只有语音 TTS 服务和若干文本/视频网关）。
- **今晚已落地（上线占位与蓄水，不做假生成）**：
  - `music.apiduo.cn` 与 `3d.apiduo.cn` 的 **DNS A 记录、Let's Encrypt 证书（至 2027-03-31，自动续期）、独立 nginx vhost、独立 Docker 容器与独立 SQLite 库** 全部上线。
  - 页面为精美的品牌 Coming Soon 预告页 + **真实入库的邮箱预约系统**（`POST /api/waitlist` 存 SQLite `launch_waitlist` 表，`UNIQUE(site_id, email)` 去重、防刷限流，管理端 `GET /api/admin/waitlist` 可导出）。
  - **套餐表为空、不发放不可用的新手积分、页面没有「立即生成音乐/生成3D」假按钮**。
- **明天需要拍板**：
  - 你想接哪家音乐上游与 3D 上游？（常见可选：Suno 第三方 API（sunoapi.org / goapi 等）、MiniMax music-2.0；3D 可选 Tripo3D / Meshy / 腾讯混元 3D 官方 API。）
  - 如果提供对应上游的 API Key（或告诉我走自建中转），我可以直接按现有「模型契约 + `jobEngine` 异步任务轮询」架构接入 `/suno` 或异步 3D 接口，把这两站从预约状态切换为正式售卖，上线各自的音色/曲风池与三阶段精模池。

### 2.2 语音配音上游细节（配音站 `audio.apiduo.cn` 已上线真实配音）

- **今晚已落地的真实上游**：
  - **豆包语音合成 3.0**（你自建的 `audios-tts3` 容器，`https://audios.1task.cn/v1/audio/speech`）：已实测 `multi_female_tuanzi_v3_uranus_bigtts`（0.8s 出音）、`multi_male_sunwukong_v3_uranus_bigtts`、`multi_female_lingling_v3_uranus_bigtts` 三个音色稳定返回 200 MP3。其它测试的 3.0 音色返回 400 `not enabled for this API key`（未对当前火山 Key 开通）。
  - **Edge TTS**（你自建的 `audios-edge` 容器，`https://tts-lite.1task.cn/v1/audio/speech`）：15 种普通话/东北话/陕西话/粤语/台湾腔/英/日/韩/法音色已实测返回 200 MP3（注意：`Xiaohan`、`Xiaomeng`、`Xiaoshuang`、`Ava`、`Andrew` 实测返回 502/400，已排除在目录外）。
- **明天可选复核**：
  1. 如果配音站量大，是否要给你的火山引擎语音 Key 在火山控制台**多开通几个 3.0 精品音色**（如知性女声 `zh_female_vv_uranus_bigtts`、男声解说等）？开通后告诉我音色 ID，我加进配音站列表（无需重启或一键热更）。
  2. **豆包 ASR（语音转文字）与声音克隆（`seed-icl-2.0`）**：当前 `audios` 适配器容器只跑了 `ADAPTER_ENGINE=doubao-tts-3`（纯合成），没有跑 ASR 或 `doubao-audio`/`seed-icl-2.0` 引擎，所以配音站**没开转写与克隆按钮**。明天如需要，可在火山控制台开通后单起一个 `audios` 容器实例（不同 `ADAPTER_ENGINE`），我再把转写/克隆接进配音站。

### 2.3 网关里 `omni` 模型 429 与渠道 26（`qwen2api`）异常

- **证据**：`qwen3.8-omni-flash` 同时挂在渠道 26（`qwen2api`，`https://qwen2api.1task.cn`）和渠道 71（`sop`，`https://sophteam.1task.cn/code`）。
  - 经网关调用 omni 全部 429，ClickHouse 错误日志显示 10 次全是打到 **channel_id=26** 报 `status_code=429, upstream rate limited`（近 7 天渠道 26 共 26 次请求，**0 成功、26 报错**）。
  - 直连渠道 71 上游 `qwen3.8-omni-flash` 纯文本返回 200，但传 `modalities:["text","audio"]` 时上游**只返回了文本没有返回 `message.audio`**（说明 sop 这个上游不透传或忽略音频输出模态参数）；`qwen3.5-omni-plus` 在渠道 71 返回 404 不存在。
- **建议明天处理**：检查渠道 26（`qwen2api`）是不是上游账号挂了或限流卡死，修好或禁用该模型在渠道 26 的路由，避免 omni 请求一直落到 26 上 429。

---

## 三、🟠 P1：网关侧统一用户账本展示与生态订阅站扩展（需避开当前并行发版窗口）

### 3.1 网关 `apiduo-cn` 正在由另一会话高频发版

- **观察到的事实**：我们 00:00 核查时 `apiduo-cn` 镜像是 `0.0.449/0.0.450`，00:16 已变为 `0.0.453`，00:35 已变为 **`0.0.454`**（`ghcr.io/apiduo/apiduo:0.0.454`，健康运行中），`origin/main` 与本地 `main` 分支也因此存在分叉（另一分支推送了 `feat/wb-pure-credit-packs` 的 `95ceba946` 等提交，主工作树本地 `main` 停在 `e040a110c`）。
- **今晚纪律**：为了**不撞车、不把别人的热修回滚**，今晚**没有修改、没有重启 `apiduo-cn` 容器，也没有合并/覆盖主仓 `main` 分支代码**。WorkBuddy 积分站（`workbuddy.apiduo.cn`，纯积分包模式）已由该会话独立上线且运行正常。
- **明天需要做的合并对齐**：
  - 主仓本地 `main`（`e040a110c`，多了两条 evidence 文档提交）与 `origin/main`（`20a5c3d1b`）分叉，明天跑一次 `git rebase origin/main`（只涉及 docs 提交，无冲突）对齐即可。

### 3.2 把 Studio 各独立站账本挂到网关后台「用户管理 → 独立站配额」列（可选增强）

- **网关原生能力已具备**：`model/apiduo_user_domain_studio.go` 已内置 `studioSiteDomainProvider`（支持 `point / image_count / video_ms / src_char / output_kchar / call_std / call_deep / storage_mb` 量纲，支持汇总展示与 `billing:write` 权限客服补偿，按 `external_id = apiduo users.id` 精确映射）。
- **为什么今晚没直接启用**：启用它需要在网关 `apiduo-cn` 容器环境变量里设置 `APIDUO_STUDIO_DB_DSN`（MySQL DSN）+ `APIDUO_STUDIO_SITES`，而我们的 Studio 站目前为了隔离安全用的是**各自容器卷内的 SQLite**（`/opt/<folder>/data/ledger.sqlite`），且网关 `APIDUO_STUDIO_DB_DSN` 只支持**单个 MySQL DSN** 连接串（多库需要在一个 MySQL 实例里）。
- **明天方案（若要启用，只需约 30 分钟迁移）**：
  - 方案 A（推荐，改动小）：在 `apiduo-cn-mysql` 中建一个独立库 `studio_matrix_ext` 和一个**只授予该库权限的低权限 MySQL 账号**，写一个每 30 秒从各 Studio SQLite **单向同步只读副本**到 `studio_matrix_ext` 的小同步容器（不碰源库写路径），把网关 `APIDUO_STUDIO_DB_DSN` 指向这个只读镜像库（同步库结构严格对齐 `sites / users(含 identity_realm, external_id) / quota_grants / subscriptions / jobs / orders / ledger_entries` 字段名，`ledger_entries` 需补 `change_type` 等列映射）。这样网关后台可实时看到所有站在线余额与消耗，且补偿走网关原生接口（若开启补偿需反向写回 API 而非直接写镜像库——所以**镜像库建议只读展示、关闭 `APIDUO_STUDIO_ENABLE_COMPENSATION`**，补偿走各站自己的 `/api/admin/grant-compensation`）。
  - 方案 B：保持各站独立后台发卡与补偿接口不变，统一用一个「矩阵运营看板」聚合查询 11 个 BFF 的 `/api/admin/*` 指标（无需动 `apiduo-cn` 一行代码或环境变量，推荐，更安全）。明天你拍板选 A 还是 B。

### 3.3 跨站登录体验

- **已查实**：网关登录 Cookie `new_api_refresh` 设置了 `Domain=apiduo.cn`，但带 `SameSite=Strict` 且 `Path=/api/user/auth`（HttpOnly 刷新令牌），浏览器跨子域直接访问页面不会带它，因此**「在 `apiduo.cn` 登录后第一次打开 `image.apiduo.cn`」仍需在首次进入时登录一次**（密码统一为 apiduo 账号密码）。
- **今晚已解决「矩阵内部跳转免密」**：所有 Studio BFF 站之间已内置 **HMAC-SHA256 签名 + jti 单次消费防重放 + 90 秒过期** 的跨站免密票据接口（`POST /api/auth/sso-ticket` → `GET https://目标站/api/auth/sso?ticket=...`）。只要用户在**任意一个 Studio 工作台**登录过，再点顶栏「全部工作台 ▾」切换到其它任何 Studio 站（包括图片/未来/视频老站），**无需重新输密码**，自动完成登录并发放目标站新手礼包；账本仍严格隔离。

---

## 四、🟡 P2：合规、备案与域名收口

1. **ICP 备案号展示**：
   - 所有今晚新上的 `*.apiduo.cn` 站点均已**清空 `sitePresets.json` 里原型占位的「（演示）」假备案号**，页脚不展示假 ICP 号（合规）。
   - 请明天确认：你的 `apiduo.cn` 主域名是否已在工信部完成 ICP 备案？如有正式备案号，请发给我（格式如 `京ICP备2026xxxxxx号-1`），我一次性写入全部 `*.apiduo.cn` 站点的页脚展示。若备案接入商（阿里云/腾讯云）要求新增接入备案，海外服务器（当前 `154.40.45.22`）+ 未备案域名在国内部分地区访问可能有限制，**建议明天在国内机房（如有备案服务器）做一层备案接入或 CDN 回源**。
2. **旧域名 `*.1task.cn` 与 `image.1task.cn` 的处理**：
   - 部分早期 `sitePresets.json` 注释里写过 `image.1task.cn`，但本次全部正式入口统一为 `*.apiduo.cn` 二级域名（符合你的全局约定）。
3. **DNSPod / 阿里云 DNS 插件注意**：
   - acme.sh 官方自带的 `dns_ali.sh` 遇到重复 TXT 记录报 `DomainRecordDuplicate` 会直接中断；我已在 `ai-prod` 部署了幂等精确插件 `/root/.acme.sh/dnsapi/dns_ali_exact.sh` + `/opt/acme-helpers/ali-txt-ops.mjs`。
   - **今晚新签的 8 个证书续期方式均为 `Le_Webroot='dns_ali_exact'`（持久路径，重启不丢）**；`video.apiduo.cn` 也是用 `dns_ali_exact` 签的。**请不要删除 `/opt/acme-helpers/ali-txt-ops.mjs` 与 `~/.acme.sh/dnsapi/dns_ali_exact.sh`**，否则这些域名续期会失败。
4. **测试覆盖与未做的极端项（如实说明）**：
   - 各站自动化单测（含账本守恒、跨池抵扣、失败退款、并发取消竞态、卡密防重、支付回调验签防篡改防重放）+ 线上真实上游 E2E（真实出图/出视频/出配音/出文本/出报告）均已执行通过并清理测试数据。
   - **未在今晚做「真实人民币付款」端到端测试**（因为 dulupay 域名白名单未开），该项在白名单开通后须补一次真实小额（如 ¥1 或最低 ¥29）付款与退款验证。
   - **未做跨机多副本数据库共享**：目前每个站是独立 1 个容器 + 1 个本地 SQLite（单副本强一致、无锁竞争、宕机由 Docker `restart: unless-stopped` 自动拉起）；如果未来某个站流量大到需要 2 个以上容器实例横向扩容，需要把该站账本切到共享 MySQL（改动点仅在 `ledgerDb.mjs` 存储驱动层，SQL 写法已经是标准 SQL）。
