# Token Plan 站点矩阵详情一致性与保留键保护上线报告（0.0.494）

- 日期：2027-01-01
- 代码提交：`2e3a1952f`（`fix(sites): make tokenplan detail readable and reserve its notify-only scope key`）
- 镜像 tag：`apiduo-v0.0.494`（GitHub Actions run `53152594739` 全绿）
- 上线范围：`ai-prod`（`apiduo.cn` / `tokenplan.apiduo.cn` / `workbuddy.apiduo.cn`）已从 `0.0.492` 升级至 `0.0.494`；`core-4` 本次未改动（并行会话已独立升级至 `0.0.492`）。

## 1. 问题与修复内容

1. **`GET /api/apiduo/admin/sites/tokenplan` 返回 404**
   - 原因：`AdminListSiteProfiles` 在列表尾部追加了 `tokenplan` 虚拟通知条目（`kind='gateway_surface'`, `notify_only=true`），而 `AdminGetSiteProfile` 只查 `apiduo_site_profiles` 表。
   - 修复：`AdminGetSiteProfile` 识别到 `tokenplan`（不区分大小写）时返回 HTTP 200 只读详情：`site_key='tokenplan'`、`kind='gateway_surface'`、`notify_only=true`、`lock_revision=0`、`live_version=0`、`live=null`、`revisions=[]`（空数组而非 `null`）、`draft` 为列表同款摘要文档。真实站点与不存在站点的详情/404 行为完全不变。
2. **保留字冲突可产生「永远发布不了的死锁站点」**
   - 原风险：`POST /api/apiduo/admin/sites` 或 `model.CreateSiteProfileDraft` 未保留 `tokenplan`，一旦有人用 `site_key='tokenplan'` 创建真实站点档案，列表会同时出现真实行与虚拟条目，且该行的草稿/发布/套餐接口又全部被 `TOKENPLAN_NOTIFY_ONLY` 拦截。
   - 修复：在 `AdminCreateSiteProfile` 和 `model.CreateSiteProfileDraft` 双层拦截 `site_key='tokenplan'`（不区分大小写），统一返回 `400 TOKENPLAN_NOTIFY_ONLY`（新增 `model.ErrTokenPlanNotifyOnly` 哨兵错误）。列表接口同时过滤任何外部直接写入的同名残留行，确保 `tokenplan` 最多只有一条虚拟通知条目。
3. **`tokenplan` 大小写不一致导致配置/偏好读写分裂**
   - 原风险：`IsTokenPlanNotifyScope` 用 `EqualFold` 匹配，但 `LoadSiteNotifyConfig` / `SaveSiteNotifyConfig` / 用户 `remind-pref` 按原字符串拼 SQL 等值查询，在区分大小写的排序规则下用 `TokenPlan` 写入、`tokenplan` 读取会读不到同一行。
   - 修复：新增 `model.NormalizeNotifyScopeSiteKey`，在 `LoadSiteNotifyConfig`、`SaveSiteNotifyConfig`、`IsUserSiteRemindDisabled`、`SetUserSiteRemindDisabled`、`UserRemindDisabledSet` 及 `remind-pref` 两个 Handler 中统一归一化为常量 `tokenplan`。
4. **`site-matrix/guide` 自描述契约同步**
   - 更新 `tokenplan` 规则说明，明确 `GET /api/apiduo/admin/sites/tokenplan` 返回 200 只读详情及保留键/写接口的 `400 TOKENPLAN_NOTIFY_ONLY` 语义。

## 2. 测试与线上验证

- 单测：新增 `controller/apiduo_site_tokenplan_detail_test.go`（TDD 基线先红后绿），覆盖详情 200、不存在站点 404、保留键三种大小写创建拒绝（含 model 直调拒绝）、6 个写接口 `TOKENPLAN_NOTIFY_ONLY`、notify-config 与 remind-pref 跨大小写一致性、guide 说明。`controller`/`model` 站点与通知相关测试及 `service` 整包通过；`go vet`、`markercheck` 通过，上游合并预算零增长（改动均为 apiduo 自有文件）。
- 部署：`backup-cn.sh`（编号 `20270101-225114`）→ `.env` `APIDUO_IMAGE_TAG=0.0.494` → `deploy-apiduo-cn.sh 0.0.494`。容器 `healthy`、`RestartCount=0`，无停机 `.pending` 保护标记，部署后 `preflight` 为 `OK=44 WARN=0 FAIL=0`。
- `apiduo.cn` 前后端 E2E（测试用户统一前缀 `ae494_` / `dsprobe_`）：
  - 新特性接口全部通过：列表仅 1 个 `tokenplan`、详情 200（含大小写 URL）、普通不存在站点 404、真实站点 `workbuddy` 详情 200、创建保留键 400、`plans` 绑定 400、跨大小写 notify-config 与 remind-pref 一致、普通用户访问详情仍 403、`guide` 更新生效。
  - 真实 Chromium 验证：`apiduo.cn/`、`/coding-plan`、`tokenplan.apiduo.cn/`、`workbuddy.apiduo.cn/` 匿名访问全部 HTTP 200 且无 JS 异常；UI 表单登录 `apiduo.cn` 200；`/coding-plan/console` 侧边栏显示「返回仪表板」（`/dashboard/overview`）与「控制台」（`/dashboard`）区分正常；超管 `/sites` 点击 Token Plan 正常进入纯通知配置页。
  - deepseek 模型实测（`apiduo.cn` 开发者裸 `sk-`）：
    - `deepseek-v4.1-flash-1214` 串行间隔 3s 非流式 **4/4 返回 200**（耗时 4.1–6.6s），流式 SSE **3/3 返回 200**；`deepseek-v4.1-flash-1017` 与 `deepseek-flash` 均 200；Claude 协议 `POST /v1/messages` 调 `-1214` 返回 200。
    - **裸名 `deepseek-v4.1-flash`（不带 `-1214`）在 `ai-prod` 未上架**（abilities 与上游渠道目录均无此裸名），网关正确返回 HTTP 404 `model_not_found` 且不写 CH `type=5` 日志（符合预期，且印证 `preflight` 第 7 节不计 404 的口径）。客户端正确模型名为 `deepseek-v4.1-flash-1214`。
    - 无间隔并发连打 `deepseek-v4.1-flash-1214` 时偶发上游 `xhx-chat`（#68）返回 `429 网关流式通道总速率已达当前上限` / `loomy`（#69）返回 `429 上游模型服务繁忙`；在 `RetryTimes=1` 下若重试再抽中繁忙渠道则给客户端 429，间隔串行请求则 100% 成功。
  - 清理：所有测试用户、Key、会话、订阅、meta 与提醒偏好精确删除，残留为 `0`，原订阅总数保持 `4`，`tokenplan` notify 配置恢复测试前基线 `enabled=0, [7,1], 10`。

## 3. 顺带查明的上游渠道事实（未改任何渠道配置）

- **`loomy.1task.cn`（#69）`No route to host` 根因**：`loomy.1task.cn` 解析为 `154.40.45.18`，与 `ai-prod` 本机公网 IP（`154.40.45.22`）处于**同一二层公网网段**（直连 ARP，不经默认网关）。从 `ai-prod` 对该 IP 做 50 次 TCP 连接出现 2 次（4%）`Errno 113 No route to host`；从不同网络位置的 `core-4`（跨公网）与本机 Mac 各做 50/30 次 TCP 连接均为 0 失败。说明是 **`154.40.45.18` 宿主机在二层邻居表/链路层间歇性无响应**，网关配置无法根治，建议检查该上游机器自身的网络/云防火墙 ARP 限制或将其迁移到稳定入口。
