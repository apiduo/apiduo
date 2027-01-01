# 11 个独立工作台端到端测试报告（浏览器真实点击 + 后端成品验证）

- 时间：2027-01-01 21:55–23:08（GMT+8）
- 被测版本：11 站 BFF `2fcb457`（`migrationVersion=7`）；网关 `apiduo.cn` 测试期间由并行会话升级并稳定在 `0.0.492`（22:55 左右已升至 `0.0.495`，本报告测试在 `0.0.492` 下完成，测试后网关持续健康）
- 方法：**真实 Chromium 浏览器（Playwright 驱动）访问公网域名** + **后端 API 全链路调用** + **服务端 SQLite / MySQL / ClickHouse 交叉核验**，拒绝只看前端按钮点击截图。

## 一、先纠正此前两点不准确的说法

1. **4 组双写浸泡时钟并未因 21:00 的测试/清理而重置**：
   实测 11 站 `cleanSince` 均在 `20:22:21–20:48:39` 之间、`consecutiveCleanTicks` 连续 14–24 次（每 5 分钟一次）。因为清理 SQL 包在 `BEGIN IMMEDIATE ... COMMIT` 中原子提交，后台巡检从未读到半删中间态。预计满 7 天的时间为 **2027-01-08 20:22–20:48（北京时间）**。
2. **第一轮浏览器 E2E 曾出现「10/11 通过」的假阳性**：
   当时脚本在非 API 站只点了生成按钮并等几秒截图、未查数据库，实际有 6 个站的按钮点击因「整页重载后 React 会话尚未恢复 `isLoggedIn=false` 弹出登录框」根本没发出任务请求。随后改用 **SPA 内部跳转 + 显式等待按钮文案变成「立即生成」+ 抓取真实 `POST /api/jobs` 网络响应 + 服务端终态轮询**重测，才拿到了真实的生成闭环。

## 二、关于海螺视频协议与上游链路核实（用户专门提问项）

**结论：走的是火山方舟 Ark 协议格式，链路正确，出片是真海螺视频。**

- **上游服务**：网关渠道 `18`（`name=hailuo-video`，`type=8001` 高级自定义异步），`base_url=https://hailuo.1task.cn`（号池多 Key 轮询：`sk-hailuo`、`sk-hailuo-2`、`sk-hailuo-3`）。
- **协议配置**：渠道 `other` 字段中 `advanced_async.protocol = "ark"`，`incoming_paths` 为 `/v1/contents/generations/tasks` 等，`submit.upstream_path = "/api/v3/contents/generations/tasks"`。
- **请求与响应实测**：BFF 发送 `{"model":"hailuo-video","content":[{"type":"text","text":"..."}],"duration":5,"resolution":"768P"}`（标准 Ark 视频任务体）→ 网关渠道 18 转换后提交给海螺服务 → 上游返回方舟格式任务 ID `cgt-20270101135717-...`，状态 `succeeded`。
- **成片参数实测（解析 MP4 `mvhd`/`tkhd` box）**：分辨率 `1366×768`（768P），时长 `5.875s`（海螺 5s 档实际出约 6 秒）。第一轮 212 KB 体积小仅因纯色小球画面简单压缩率高；第二轮浏览器海滩场景产出的 MP4 达 **6,788,929 字节（约 6.79 MB）**，公网 `https://video.apiduo.cn/video/<hash>.mp4` 返回 HTTP 200 `video/mp4`。
- **计费归属**：网关 `tasks` 表记录 `status=SUCCESS`，按 `per_second` 计费扣 `quota=26000`，归属子账号 `user_id=262742`（视频站专属采购子账号）；扣减来源是用户侧 `video_ms` 基础秒池（未用部分结算退回）。

## 三、11 站逐站实测结果矩阵

### A. 浏览器端到端（真实 Chromium，全部在公网 `https://<域名>` 操作）
统一流程：打开首页 → 点击「登录」弹窗 → 「快速注册」新用户 → 进「套餐价格」页点「输入套餐卡密」→ 弹窗输入卡密兑换 → 控制台核对余额 → 工作台点击生成/操作。除下表注明的个别上游瞬时限流外，**全程 0 未捕获 JS 异常**。

| 站点 | 浏览器实测流程与最终证据 | 结果 |
| --- | --- | --- |
| `translate.apiduo.cn`（译桥 API） | 注册 → 卡密 `tr_sub_29` 兑换（控制台 50,300 积分）→ `/keys` 开发者门户浏览器创建 `sk-tr-*` → 「在线 API 调试器」浏览器发送请求 **`POST /v1/translate` HTTP 200** → 调用日志 Tab 显示成功记录 | PASS |
| `search.apiduo.cn`（洞见 API） | 同上，`sk-sr-*` 浏览器调试器真实调用 **`POST /v1/search` HTTP 200**（返回搜索结果列表） | PASS |
| `image.apiduo.cn`（绘屿图像） | 注册 → 卡密 `pt_29` 兑换 → 工作台填提示词点击「立即生成」→ 抓到 `POST /api/jobs` HTTP 200（`job_cfc87429422da996`）→ 服务端终态 **`done` 交付 1 张**，页面成品区渲染 | PASS |
| `future.apiduo.cn`（未来工作台） | 注册 → 卡密 `hub_pt_29` 兑换 → 未来点工作台点击生成 → `POST /api/jobs` HTTP 200（`job_356eb894fa61aedc`）→ 服务端终态 **`done` 交付 1 张** | PASS |
| `video.apiduo.cn`（流光视界） | 注册 → 卡密充值 → 视频工作台点击生成 → `POST /api/jobs` HTTP 200（`job_ed872af40857db0a`）→ 服务端终态 **`done` 交付 1 条海螺视频**（MP4 6.79MB，公网 200 可下载）。另后端接口直连还实测出片 1 条（`job_bad8bede...`） | PASS |
| `write.apiduo.cn`（墨语写作） | 注册 → 卡密兑换 → 写作框输入短句点击生成 → `POST /api/jobs` HTTP 200（`job_290d8578afc08d63`）→ 服务端终态 **`done` 交付文本**。另后端直连跑出完整散文《春天的海港…》 | PASS |
| `marketing.apiduo.cn`（爆款工场） | 文案+海报两步骤流水线：首次浏览器跑通 `done`（`job_e6c83e...` 交付 2）；期间一次遇到上游 `429 Too many requests` 自动全额退款并取消后续步骤（保护正确）；冷却后浏览器复跑 **`done` 交付 2/2**（`job_b49472a2`） | PASS |
| `audio.apiduo.cn`（声临其境） | 注册 → 卡密兑换 → 配音工作台点击提交 → `POST /api/jobs` HTTP 200（`job_896abf46bef4ff6a`）→ 服务端终态 **`done` 交付音频 MP3** | PASS |
| `canvas.apiduo.cn`（叠境画布） | 注册 → 卡密兑换 → 工作台画布加载 → 通过浏览器会话调用 `/api/canvas/projects` 保存云端画布工程 → **HTTP 200 创建成功**（数据库 `canvas_projects` 有记录） | PASS |
| `music.apiduo.cn`（律动乐章） | 内测预约站：套餐页正确显示「内测预约阶段不开放套餐售卖」；伪造生成被服务端 **`400 MODEL_NOT_IN_SITE_CATALOG`** 拦截（不触达上游）；浏览器工作台填写邮箱点预约提交 → 展示「🎉 预约成功」卡片 | PASS（符合预约站设计） |
| `3d.apiduo.cn`（造物三维） | 同上：不开放套餐售卖、伪造生成 400 拦截、浏览器提交邮箱预约成功展示成功卡片 | PASS（符合预约站设计） |

### B. 非 API 站 `/keys` 白名单拦截
所有非 API 站在浏览器端访问 `/keys` 均正确展示 `route-guard-banner` 白名单拦截横幅；翻译/搜索 API 站 `/keys` 正常进入开发者门户。

### C. 测试期间顺带观察到的两个正常现象（非 bug）
1. **营销流水线偶发上游 429**：步骤 0 调用 `deepseek-v4.1-flash-1214` 偶尔遇到网关渠道限流 `Too many requests. Retry later.`。BFF 现有逻辑在重试仍失败后**全额退回用户预扣积分并把后续出图步骤标记为 `cancelled`**（`前序步骤未完成，本步骤未执行，预扣额度已全额退回`），账本零损失。冷却后用原前端点击重跑即 `done`。
2. **自动采购对账「124 分钟未更新」的解释**：`studioServer.mjs` 中定时对账有 `if (pending > 0)` 判断（表里有未清理的采购调用行才跑）。测试记录全部删除后 `procurement_calls` 为 0 行，定时器主动跳过，不是卡死；测试期间 `pending > 0` 时它每 15 分钟自动执行正常（`matched=1`）。

## 四、测试现场清理与最终线上状态

- **数据库清理**：按精确测试用户名前缀（`bui_*`、`bst*`、`bf_*`、`mkfinal_*`、`finte_*`）在单事务 `BEGIN IMMEDIATE...COMMIT` 中删除全部测试用户及其关联的 `orders`/`quota_grants`/`jobs`/`job_batches`/`holds`/`hold_allocations`/`api_keys`/`api_subscriptions`/`api_request_logs`/`api_window_usage`/`api_window_buckets`/`entitlements`/`grant_pools`/`ledger_entries`/`auth_sessions`/`canvas_projects`/`canvas_project_revisions` 及测试卡密。
- **预约与限流标记**：`music`/`3d` 的测试预约邮箱已从 `launch_waitlist` 清零；测试预约产生的增量限流 `rl_marker` 已恢复原始 `delta_amount=0`（仅保留基线原有的 `id=1,2` 两行，`created_at` 原值未变）。
- **磁盘素材文件**：清理了测试生成的 16 个图片/视频/音频文件（删除前已检查不被任何剩余数据库记录引用），保留非测试用户 `ap7636probe`（image 站 uid 4）及其所有数据。
- **网关侧采购子账号额度说明**：本轮真实生成在网关侧消耗了各站采购子账号（uid `262741`–`262751`）的正常 `used_quota`（如视频 `262742` 因两次真实出片各扣 26000、图像/文本子账号各有小额真实扣费），备用总池 `262731` 未用于本轮测试。上游模型调用已真实发生，属于测试消耗的通道额度；若需把各子账号额度补足，需管理员走 `POST /api/user/manage` 划拨（未做任何 SQL 直改 `users.quota`）。
- **终检（23:08）**：
  - 11 站全部运行 `2fcb457`、`migrationVersion=7`；
  - 11 站公网 `p2-readiness` 全部 **`allConsistent=true`、`invOk=true`、差异列表为空**；
  - **11 站 `cleanSince` 全部保持 `20:22–20:48` 未被本轮测试重置**，`soakDays` 已累积至 `0.095–0.113` 天（约 2.3–2.7 小时连续干净浸泡）；
  - 网关 `apiduo.cn` 正常在线（当前运行 `0.0.495`，由并行会话升级）。
