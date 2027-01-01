# 全场景独立站矩阵完整落地报告（2027-01-01）

> 用户指令：「长程任务 全部落地 需要复核的问题存文档 明天一起解决 不要阻碍你当前的任务 全部干完」
> 本报告记录截至 **2027-01-01 08:15** 已真实上线并通过公网严格 TLS 真机 E2E 验收的全部站点、账本量纲、定价毛利、跨站能力与运营工具。

---

## 一、矩阵全景：11 个独立工作台站 + 3 个网关原生站 = 14 个正式入口全部在线

所有 11 个工作台站均为 **独立 Docker 容器（只绑 `127.0.0.1`）+ 独立 SQLite 账本 + 独立会话密钥与管理 Token + 独立品牌/皮肤/套餐/控制台 + 统一 apiduo 账号体系**。网关 `apiduo-cn`（`0.0.454`）全程未改一行代码、未重启一次，preflight 保持 `OK=44 WARN=0 FAIL=0`。

### A. 网页工作台独立站（11 站，全部独立容器运行）

| # | 站点名称 | 正式入口（HTTPS 200） | 容器名 | 宿主端口 | 目录 | 量纲与池（原生） | 新手免费礼包 |
|---|---|---|---|---|---|---|---|
| 1 | 绘屿图像 | `https://image.apiduo.cn` | `apiduo-image-studio` | `127.0.0.1:39150` | `/opt/image-studio` | `point` 积分 + `image_count` 三档张池 | 200 张基础配额 + 500 积分 |
| 2 | 未来工作台 | `https://future.apiduo.cn` | `apiduo-future-studio` | `127.0.0.1:39151` | `/opt/future-studio` | `point` 未来点（跨 5 模态通用） | 1,000 未来点 |
| 3 | 流光视界 | `https://video.apiduo.cn` | `apiduo-video-studio` | `127.0.0.1:39152` | `/opt/video-studio` | `point` 积分 + `video_ms` 三档秒池 | 30s 基础秒池 + 200 积分 |
| 4 | **译桥 LinguaBridge** | `https://translate.apiduo.cn` | `apiduo-translate-studio` | `127.0.0.1:39153` | `/opt/translate-studio` | `point` 积分 + `src_char` 源字符池 | 5,000 源字符 + 300 积分 |
| 5 | **洞见搜索 Insight** | `https://search.apiduo.cn` | `apiduo-search-studio` | `127.0.0.1:39154` | `/opt/search-studio` | `point` 积分 + `call_std` 搜索次数池 | 100 次标准搜索 + 600 积分 |
| 6 | **墨语写作** | `https://write.apiduo.cn` | `apiduo-writing-studio` | `127.0.0.1:39155` | `/opt/writing-studio` | `point` 积分 + `src_char` 产出字数池 | 5,000 字配额 + 300 积分 |
| 7 | **爆款工场** | `https://marketing.apiduo.cn` | `apiduo-marketing-studio` | `127.0.0.1:39156` | `/opt/marketing-studio` | `point` 积分 + `image_count` 海报张池 | 10 张海报配额 + 300 积分 |
| 8 | **叠境画布** | `https://canvas.apiduo.cn` | `apiduo-canvas-studio` | `127.0.0.1:39157` | `/opt/canvas-studio` | `point` 画布点 + `image_count` 出图张池 | 20 张出图配额 + 300 画布点 |
| 9 | **声临其境** | `https://audio.apiduo.cn` | `apiduo-audio-studio` | `127.0.0.1:39158` | `/opt/audio-studio` | `point` 积分 + `src_char` 配音字符池 | 800 基础配音字符 + 100 积分 |
| 10 | **律动乐章 BeatWave**（内测预约） | `https://music.apiduo.cn` | `apiduo-music-studio` | `127.0.0.1:39159` | `/opt/music-studio` | **暂不售卖套餐、不发积分** | 免费邮箱预约内测（真实入库） |
| 11 | **造物三维 3D**（内测预约） | `https://3d.apiduo.cn` | `apiduo-model3d-studio` | `127.0.0.1:39160` | `/opt/model3d-studio` | **暂不售卖套餐、不发积分** | 免费邮箱预约内测（真实入库） |

### B. 网关原生门面站（由 `apiduo-cn` 按 Host 分流，独立运行中）

| 站点 | 入口 | 说明 |
|---|---|---|
| apiduo 开放平台 | `https://apiduo.cn` | 裸 `sk-*` API、美元 quota 钱包 |
| Token Plan 订阅站 | `https://tokenplan.apiduo.cn` | Coding 套餐、`sk-coding-*` 令牌 |
| WorkBuddy 积分站 | `https://workbuddy.apiduo.cn` | 纯积分包（1 年有效、充值合并积分池）、一键导入 WorkBuddy `credits` 倍率标签（由并行会话上线在 `0.0.454`） |

`https://image.apiduo.cn/sites`（或任意站 `/sites`）的总览页已升级为直达正式域名的全矩阵入口卡片，并附 Token Plan 与 WorkBuddy 积分站入口。

---

## 二、今晚新增 8 站的业务能力（全部真实上游交付，零假按钮）

1. **译桥 LinguaBridge**：日常 / 学术 / 电商 / 法律 / 审校 5 种翻译模式；术语表与语气设置；导入 `.txt/.md`；>2,400 字自动按段落 **2 路并发分段翻译合并输出**（每段独立预扣、失败分段自动退回原池）；源字符池（`src_char`）抵扣 + 积分补差；严格池方向（basic 配额不可越级抵专家模型）。
2. **洞见搜索 Insight**：标准实时搜索（扣 `call_std` 次数池或 5 积分）、AI 带引用快答（2 步流水线 20 积分）、轻量深度研究（3 检索+1 精读+报告，90 积分）、旗舰深度研究（4 检索+精读+旗舰模型长文，180 积分）。报告可一键复制 Markdown / 下载 `.md`，引用来源去重汇总。
3. **墨语写作**：纸感编辑器（字数统计、自动本地存草稿、导出 `.md`）；6 大工具（小说、长文、文案、脚本、大纲、段落精修）；稿纸内框选段落一键「润色/扩写/缩写/改写」，支持「替换原段落/追加到文末」；章节大纲卡片管理；云端历史一键载入。
4. **爆款工场**：5 个单品工具（卖点、详情页文案、社媒包、海报、视频）+ 2 个服务端多步流水线（爆款图文包 45 积分、带货短视频包 120 积分起）；支持上传商品参考图/视频首帧；流水线分步骤卡片实时展示状态与产物，前序失败后续步骤自动取消全额退款。
5. **声临其境**：接入你自建的豆包语音合成 3.0（`audios.1task.cn`，3 个已实测 200 的情感音色）+ Edge TTS（`tts-lite.1task.cn`，15 个已实测 200 的普通话/方言/粤/台/英/日/韩/法音色）。按源字符精确计费、长文自动切 ≤1500 字分段、MP3 落盘 `/audio/` 并支持 Range 206、浏览器直接试听与下载。**未开放未开通的 ASR 与声音克隆假入口**。
6. **叠境画布**：真正的无限画布（拖拽平移、滚轮缩放 30%–250%、便签/图片/视频节点拖动与编辑）；AI 出图节点与「拍成视频」图生子节点（首帧引用）；「参考衍生」分支节点；本地图片上传为节点；本地自动保存 + 云端工程保存 + **最近 30 个历史版本回滚** + JSON 导入导出。
7. **律动乐章 & 造物三维**：完整品牌落地页 + 上线预约页（邮箱格式校验、同邮箱去重、同 IP 每小时 5 次防刷，数据落 `launch_waitlist` 表，管理端 `GET /api/admin/waitlist` 导出）。明确说明为什么暂缓售卖，不放假生成按钮、不发不可用积分。

---

## 三、跨站免密 SSO 与统一产品切换器（全矩阵已打通）

- 每个 Studio BFF 顶栏均已挂载「**▦ 全部工作台 ▾**」矩阵切换器，一键展开 11 个独立工作台 + apiduo 开放平台、Token Plan、WorkBuddy 积分站三个入口。
- **跨站免密跳转机制**：已登录的 Studio 站可签发 90 秒有效期的 **HMAC-SHA256 签名一次性票据（含 jti）**；目标站 302 校验签名与过期时间，并将 `jti` 写入目标站自身 SQLite（`PRIMARY KEY` 防重放）后发放目标站 HttpOnly 会话 Cookie。首次到达目标站自动按 `external_id` 创建本站隔离用户并发放**该站自己的新手礼包**。
- **账本绝不互串**：票据只传递身份（`external_id`/`username`），不传递也不合并任何余额；11 个站各有自己的 `studio_sid` Cookie（Host-only），各自隔离。
- **安全验证**：服务端单测覆盖票据重放拒绝（第二次使用返回 302 到 `sso_error`）、过期拒绝、跨站锁站 `?site=` 拒绝；公网 Playwright 实测从译桥登录后连续免密跳转 `search → write → marketing → audio → canvas` 六站全部自动以同一账号登录成功。

---

## 四、资金安全与成本加固（同批全部落地）

- **定价毛利守恒压测**：所有新站月卡在保守 COGS 假设下压测 100% 用光毛利均 ≥ 30%（测试 `matrix-sites.test.mjs` 强制断言，卡线自动失败）。
- **防提示词注入**：原子工具只接受 `toolKey` 白名单，系统提示词由服务端 `server/toolPrompts.mjs` 构造并用 `<user_input>` 标签包裹输入，**服务端忽略前端直传的 `params.systemPrompt`**（单测验证伪造 systemPrompt 不会进入上游 `messages[0]`）。
- **防模型名/分辨率错配**：视频多分辨率规格按 `model::resolution` 精确匹配，扣费池与下发上游的分辨率同一份规范化参数。
- **结算幂等与防重 POST**：终态 `settled_at` + 单一 `settle:...:done` 幂等键在同一事务写回；崩溃时状态不确定的 `submitting` 批次只退款不重 POST。
- **批次级 COGS 估算**：每次成功交付记录上游 COGS（USD），`/api/admin/stats` 直接返回本站累计 COGS 与人民币估算、订单营收、卡密余量、任务成功率与各池余量，方便算真实毛利。
- **管理端自描述接口**：每站均有 `GET /api/admin/guide`、`/api/admin/schema`、`/api/admin/stats`（头 `x-studio-admin`）。
- **低余额企业微信自动告警**：已在 `ai-prod` 写入 cron `/opt/studio-ops/check-purchase-wallet.sh`（每 15 分钟检查采购账号 `studio_image_bff_prod` 钱包，低于 $10 自动推企微告警，4 小时去重）。
- **ACME 证书续期持久化**：今晚新签的 8 个证书全部使用已持久化到 `/opt/acme-helpers/ali-txt-ops.mjs` + `/root/.acme.sh/dnsapi/dns_ali_exact.sh` 的幂等 DNS 插件，证书有效期至 **2027-03-31**，自动续期 + reload nginx。

---

## 五、运维速查（在 `ai-prod` 服务器上操作）

```bash
# 1. 统一发卡（自动从对应站 .env 读管理 Token，不回显 Token）
bash /opt/studio-ops/bin/issue-redeem-code.sh translate tr_p89 1
bash /opt/studio-ops/bin/issue-redeem-code.sh audio au_p29 1
bash /opt/studio-ops/bin/issue-redeem-code.sh search sr_p79 1
# 站点简称：image | future | video | translate | search | write | marketing | canvas | audio | music | model3d

# 2. 一键查看全 11 站健康、用户数、营收、任务状态与卡密余量
bash /opt/studio-ops/bin/matrix-health-report.sh

# 3. 查看某站全部管理接口说明
TOKEN=$(grep '^STUDIO_ADMIN_TOKEN=' /opt/translate-studio/.env | cut -d= -f2-)
curl -sS --noproxy '*' -H "x-studio-admin: $TOKEN" http://127.0.0.1:39153/api/admin/guide

# 4. 导出音乐/3D 预约名单
TOKEN=$(grep '^STUDIO_ADMIN_TOKEN=' /opt/music-studio/.env | cut -d= -f2-)
curl -sS --noproxy '*' -H "x-studio-admin: $TOKEN" http://127.0.0.1:39159/api/admin/waitlist
```

---

## 六、测试与清理证据

- **自动化测试**：
  - 服务端 `node:test`：**21/21 通过**（原有 13 项 + 内核 SSO/画布/预约扩展 2 项 + 全站业务集成与毛利压测 6 项）。
  - 前端 `vitest`：**256/256 通过**（27 个文件）。
  - TypeScript `tsc --noEmit`：**0 错误**；生产构建通过。
- **公网严格 TLS Playwright 真机 E2E**（全部在 `*.apiduo.cn` 正式域名上完成，`ignoreHTTPSErrors: false`，Let's Encrypt 证书链严格校验）：
  1. 译桥：真实中译英返回流畅译文 + `tr_p29` 卡密真实入账成功；
  2. 洞见搜索：SSO 免密登录 → AI 带引用快答真实产出带来源报告 + `sr_p29` 卡密入账；
  3. 墨语写作：SSO 免密 → 真实生成小说正文自动追加到稿纸；
  4. 爆款工场：SSO 免密 → 一键图文包流水线产出真实卖点文案与商业海报；
  5. 声临其境：SSO 免密 → 豆包 3.0 团子音色真实出 40,365 字节 MP3 并持久落盘播放（扣费 100→97 积分，精确 24 字×0.1）+ `au_p29` 卡密入账；
  6. 叠境画布：SSO 免密 → 生成真实「萃乌龙」海报节点并保存到云端 v1；
  7. 音乐/3D：预约表单真实提交成功入 `launch_waitlist`，`/panel` 返回 404；
  8. 矩阵切换器面板与 `/keys` 白名单守卫验证通过；
  - **全程 JS 运行时错误 `JS_ERRORS = 0`**。
- **测试数据清理**：网关测试账号 `mxui62134151`（uid `262740`）及其令牌/会话已精确删除，网关 `users` 总数恢复为 **116**；11 个 Studio 库的测试用户、订单、配额、流水、画布工程、测试卡密与测试生成的图片/音频文件已全部删除并复核为 **0**。

---

## 七、明天复核事项

所有需要你在明天拍板或登录第三方后台操作的事项，已单独整理为一份详细清单（含实测证据、影响范围、一键执行方案），路径：
- 主仓：`docs/apiduo/tomorrow-review-backlog-2027-01-01.md`
- 其中最重要的三件事：**① dulupay 商户后台给域名开白名单（目前连主站 `apiduo.cn` 都没过白，影响网关主站和 WorkBuddy 积分站充值）；② 给上游采购钱包划拨额度（当前 $49.74）；③ 音乐与 3D 上游选型、ICP 备案号提供**。
