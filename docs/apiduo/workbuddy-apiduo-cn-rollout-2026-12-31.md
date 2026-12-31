# WorkBuddy 积分独立站上线报告（workbuddy.apiduo.cn，2026-12-31）

## 1. 结论与线上最终状态

- **正式入口**：`https://workbuddy.apiduo.cn`（WorkBuddy 积分独立站，`site_key=workbuddy`，模板 `credits-v1`，量纲「积分」，`Q = 1 积分 = 500,000 quota`）。
- **所属实例**：部署在 `ai-prod`（`154.40.45.22`）现有 **`apiduo-cn`** 容器内，与 `apiduo.cn`（主站 `full` 门面）和 `tokenplan.apiduo.cn`（Token Plan 门面）**同实例、按请求 Host 分流**，用户账号库共享。
- **线上版本**：`ghcr.io/apiduo/apiduo:0.0.449`（从 `0.0.445` → `0.0.448` → `0.0.449` 两次平滑滚动升级，无停机维护窗口，ClickHouse 未做结构迁移）。
- **配置钉死与信任域**：
  - `/opt/apiduo-cn/.env`：`APIDUO_IMAGE_TAG=0.0.449`（已同步钉死，防止裸 `docker compose up` 回退）。
  - `/www/data/apiduo-cn/.env`：`SESSION_COOKIE_TRUSTED_URL=https://apiduo.cn,https://tokenplan.apiduo.cn,https://workbuddy.apiduo.cn`（`SESSION_COOKIE_SECURE=true`、`SESSION_COOKIE_DOMAIN=.apiduo.cn` 保持原值）。
- **Preflight**：`OK=44 WARN=0 FAIL=0`；`users` 表上线前后均为 **115**（零测试用户残留）；测试用临时 PAT 已吊销删除（吊销后请求返回 401）；测试产生的 3 笔未支付订单已按精确 ID 删除，`subscription_orders` 无测试残留。

## 2. 基础设施与入口配置

| 项 | 配置 |
| --- | --- |
| 阿里云 DNS | `workbuddy` A → `154.40.45.22`（TTL 600，RecordId `2138632170263801856`） |
| TLS 证书 | Let's Encrypt ECC（`acme.sh dns_ali` 签发，`CN=workbuddy.apiduo.cn`，有效期至 **2027-03-31**，ARI 下次续期 2027-02-28，`dns_ali` 自动续期 + reload nginx） |
| 证书安装路径 | `/www/server/panel/vhost/cert/workbuddy.apiduo.cn/{fullchain,privkey}.pem` |
| Nginx vhost | `/www/server/panel/vhost/nginx/workbuddy.apiduo.cn.conf`（80：ACME + 301）与 `workbuddy.apiduo.cn-ssl.conf`（443：TLS1.2/1.3、HTTP/2，`server_name workbuddy.apiduo.cn` → `http://apiduo_wb_llm` = `127.0.0.1:39047`） |
| 访问日志 | `/www/wwwlogs/workbuddy.apiduo.cn.log`（`apiduo_wb_perf` 格式，含 `rt=`） |
| 与 `tokenplan.apiduo.cn` 关系 | 未改动 `tokenplan.apiduo.cn` 的 nginx 与静态 `APIDUO_CODING_HOSTS` / `APIDUO_CODING_PUBLIC_ORIGIN` env，三者互不干扰 |

## 3. 站点配置（通过 Agent 优先 REST API 发布，`version=1`）

- **接口方式**：全程使用临时 Root PAT（`site:read` / `site:write`）调用 `/api/apiduo/admin/sites/*` 完成建站、建套餐、预检、发布与健康检查；预检 `host_unique` / `plan_valid` / `models_ok` 全 pass，`GET /api/apiduo/admin/site-matrix/health` 返回 `bucket=ready`。
- **套餐（3 档专属，`site_key='workbuddy'`，`allow_balance_pay=false`，月有效期到期清零，禁钱包购买与回退）**：

| Plan ID | 名称 | 人民币售价 | 包含积分 | 5 小时积分上限 | 每周积分上限 | 并发 | Token 上限 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 69 | 体验包 | ¥19.90 | 1,000 | 200 | 500 | 3 | 5 |
| 70 | 标准版（推荐） | ¥69.00 | 4,000 | 600 | 1,800 | 6 | 5 |
| 71 | 专业版 | ¥199.00 | 13,000 | 1,600 | 5,000 | 10 | 10 |

- **模型积分单价与目标映射**（`target_id` 全部对齐 `apiduo.cn` 当前 `coding` 分组启用渠道 68/69，绝不用不存在的别名计费）：

| 公开模型名 `public_id`（客户端可见） | 网关目标模型 `target_id` | 输入积分/1M | 输出积分/1M | 缓存命中积分/1M | WorkBuddy `credits` 标签 |
| --- | --- | --- | --- | --- | --- |
| `deepseek-v4.1-flash` | `deepseek-v4.1-flash-1214` | 2.2 | 8.8 | 0.04 | `0.11x` |
| `qwen4-max` | `qwen4-max` | 10.6 | 31.8 | 1.06 | `0.53x` |
| `glm-5.3-flash` | `glm-5.3-flash` | 5.6 | 19.6 | 0.56 | `0.28x` |
| `kimi-k3` | `kimi-k3` | 32.4 | 162 | 3.24 | `1.62x` |

- **登录方式**：`auth_methods=["password"]`（`password_login_enabled=true`，暂不开匿名手机号短信直接登录，与主站当前安全策略一致）。
- **收款方式**：支付宝 + 微信（线上 `PayMethods` 已启用支付宝/微信，易支付 `EpayId` 已配置；人民币金额直接取 `SalePriceFen/100`，不受主站 `display_currency` 影响）。
- **登录页专属 Slogan**：通过 `apiduo_appearance_setting.login_domain_rules` 配置精确匹配 `workbuddy.apiduo.cn`（`积分畅用全模型，为 WorkBuddy 而生`、域名胶囊 `workbuddy.apiduo.cn`），主站 `apiduo.cn` 原 Slogan 不变。

## 4. 本次发版代码内容（`0.0.448` / `0.0.449`）

1. **多独立站矩阵 P0**（合并入 `main`，tag `apiduo-v0.0.448`）：
   - DB 版本化站点配置（`apiduo_site_profiles` / `_revisions`）+ 预检/发布/回滚 + `site_profiles` 同步 topic 多节点热同步。
   - 后台 `/sites` 配置中心；按「面向机器/Agent」规范提供 `site:read` / `site:write` PAT scope（minRole=RootUser）、`GET /api/apiduo/admin/site-matrix/{guide,schema,health}` 自描述端点、显式非 200 业务 HTTP 状态码与稳定 `code`、乐观锁冲突 `409 SITE_REVISION_CONFLICT` 回带 `current_lock_revision`。
   - `credits-v1` 薄荷绿积分落地页、控制台一键导入 WorkBuddy（新建 `sk-coding` 专用 Key 并内嵌带 `credits` 标签的模型配置）、按 Host 隔离套餐与订阅列表。
   - 计费冻结：购买快照冻结 `coding_model_rates` 与 `quota_per_credit`（Q），请求预扣前写入 `BillingSnapshot`（`tiered_expr`、`GroupRatio=1`），别名映射严格模式且未映射模型在到达上游前拒绝。
2. **安全与防误伤加固（`0.0.448`/`0.0.449` 补丁）**：
   - **主站防抢占**：子站禁止认领或修改主站通用套餐（`site_key=""`），禁止占用 `APIDUO_CODING_HOSTS` 静态门面域名；子站有订阅后 `Q` 锁定不可改；发布预检对不在 `coding` 组启用渠道的 `target_id` 直接报错阻断。
   - **双向跨站购买守卫**（线上实测抓获）：修复了「守卫只在 `plan.SiteKey != ""` 生效，导致从子站能买主站套餐、从主站也能买子站套餐」的漏洞。现在双向严格匹配：子站 Host 只能买本站套餐（连主站 `site_key=""` 也拒），非子站 Host（主站/静态站）只能买未归属套餐，杜绝跨站串购和支付回跳错域。
   - **支付金额与回跳**：站点套餐人民币收款恒按 `SalePriceFen/100`（实测 ¥19.90 精确）；支付回跳与通知地址按 `CodingPublicOriginForRequest` 优先取站点 `public_origin`（`https://workbuddy.apiduo.cn`），不误用 `tokenplan.apiduo.cn`。
   - **落地页排版修复**：尝鲜贴纸取最低套餐价（¥19.9）并上移避免遮挡按钮、套餐按 `sort_order` 升序、消除「积分」拼接空格、窗口标签改为「5 小时/每周积分上限」、模型卡展示完整模型名、`health` 接口指针类型误报修复。

## 5. 验证结果与证据

- **接口隔离**：`workbuddy.apiduo.cn` 公开套餐仅返回 `[69 体验包 ¥19.9, 70 标准版 ¥69, 71 专业版 ¥199]`；主站 `apiduo.cn` 与 `tokenplan.apiduo.cn` 公开套餐仍为原有 `[4 Lite, 7 Pro, 8 Max, 15 Ultra, 9 Team]`，完全不受子站影响；`/api/status` 在子站返回 `surface=coding, system_name=WorkBuddy 积分站` 且响应头含 `Vary: Host`、`Cache-Control: no-store, private`。
- **购买守卫实测（`0.0.449` 公网）**：
  - 子站 Host 买主站套餐 `plan_id=4` → 拦截 `This plan belongs to another site and cannot be purchased from this domain`；
  - 主站 Host 买子站套餐 `plan_id=70` → 拦截 `This plan belongs to an independent site and must be purchased on that site's domain`；
  - 本站购买 `plan_id=69` 余额支付 → 拦截 `Balance payment is disabled for this site plan`；
  - 本站易支付下单 `plan_id=69` → 实收金额 `"money":"19.90"`，回跳 `return_url=https://workbuddy.apiduo.cn/api/subscription/epay/return`。
- **浏览器 E2E（Chromium 真浏览器公网 HTTPS）**：落地页 `data-testid="credits-site-landing"` 正常渲染，价格与倍率标签正确；匿名点击「立即订阅」正确跳转 `/sign-in?redirect=%2Fconsole` 且密码登录表单可用；全程 `pageerrors=0`、`5xx=0`。截图见 `docs/apiduo/e2e-workbuddy-apiduo-cn/`。

## 6. 回滚与运维手册

- **应用回滚**：在 `ai-prod` 执行 `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.447`（注意：回滚到旧版前需把 `/opt/apiduo-cn/.env` 的 `APIDUO_IMAGE_TAG` 一并改为旧版；回滚后 DB 里已建的子站配置表与 `site_key` 列保留但旧版代码忽略）。
- **入口配置备份**：`/www/backup/apiduo-cn/pre-0.0.448-20261231-214717/`、`pre-0.0.449-*`（含 `opt.env`、`app.env`、`docker-compose.apiduo-cn.yml` 与套餐/订阅/站点表 dump）。
- **关闭子站入口**：`POST /api/apiduo/admin/sites/workbuddy/enabled {"enabled": false}` 立即停用子站门面（回落主站 full 门面）；或在 `/sites` 后台下架套餐。
- **后续扩 10～20 个子站**：新站仍需三步运维前置——① 阿里云加子域 A 记录指向 `154.40.45.22`；② `acme.sh --issue --dns dns_ali` 签证书并配独立 nginx vhost（复用 `apiduo_wb_llm` 模式、换独立 zone 名）；③ 把 `https://<新域名>` 追加到 `/www/data/apiduo-cn/.env` 的 `SESSION_COOKIE_TRUSTED_URL` 并滚动重载 `apiduo-cn`（预检 `origin_not_trusted` 会自动拦截漏配）。随后 Agent 即可凭 `site:read`/`site:write` PAT 全自动建站发布。
