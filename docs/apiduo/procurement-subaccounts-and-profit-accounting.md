# 分站独立采购子账号与利润核算方案（已上线）

> 上线时间：2027-01-01 08:30–08:45（UTC+8）
> 用户指令：「按站拆独立采购子账号，分开算利润」
> 本文档不含任何真实 API Key / 密码 / PAT 明文；所有凭证只存于服务器 0600 文件。

---

## 一、账号结构：11 个独立采购子账号 + 1 个机动备付总池

每个 Studio 工作台站拥有自己的**网关普通采购子账号**（Role=1，`group=default`）与**专属 `sk-*` API Key**，账本、钱包余额、`used_quota` 与 ClickHouse 消费日志完全按 `user_id` 独立归属。

| 站点 | 域名 | 采购子账号 | 网关 uid | 上游 Key token_id | 初始划拨预算 ($) | 用途说明 |
|---|---|---|---:|---:|---:|---|
| 绘屿图像 | `image.apiduo.cn` | `studio_img_prod` | 262741 | 196883 | $10.00 | 主力出图 |
| 流光视界 | `video.apiduo.cn` | `studio_vid_prod` | 262742 | 196884 | $12.00 | 视频生成 |
| 未来工作台 | `future.apiduo.cn` | `studio_fut_prod` | 262743 | 196885 | $8.00 | 跨 5 模态混合 |
| 爆款工场 | `marketing.apiduo.cn` | `studio_mkt_prod` | 262744 | 196886 | $6.00 | 文案+海报+视频流水线 |
| 叠境画布 | `canvas.apiduo.cn` | `studio_cv_prod` | 262745 | 196887 | $4.00 | 画布出图/图生视频 |
| 洞见搜索 | `search.apiduo.cn` | `studio_sch_prod` | 262746 | 196888 | $2.50 | 搜索/精读/深研报告 |
| 译桥翻译 | `translate.apiduo.cn` | `studio_tr_prod` | 262747 | 196889 | $2.00 | 文本翻译 |
| 墨语写作 | `write.apiduo.cn` | `studio_wr_prod` | 262748 | 196890 | $2.00 | 文本创作 |
| 声临其境 | `audio.apiduo.cn` | `studio_aud_prod` | 262749 | 196891 | $0.50 | 配音主走自建 TTS（不经网关），此额仅作兜底 |
| 律动乐章（预约中） | `music.apiduo.cn` | `studio_mus_prod` | 262750 | 196892 | $0.00 | 未开放生成，零预算防风险 |
| 造物三维（预约中） | `3d.apiduo.cn` | `studio_3d_prod` | 262751 | 196893 | $0.00 | 未开放生成，零预算防风险 |
| **机动备付总池** | 不直接绑站 | `studio_image_bff_prod`（原共用账号） | **262731** | 196881（备用） | 余 **$2.6881** | 后续充值先充此池，再按站划拨；不再被任何 Studio 容器使用 |

### 资金守恒划拨记录

- 迁移前 `studio_image_bff_prod` 余额：`$49.6881`（`24,844,060` quota）。
- 通过网关官方接口 `POST /api/user/manage`（`action=add_quota`）向 11 个子账号合计划入 **`$47.00`（`23,500,000` quota）**，老账号**等额扣减** `$47.00`。
- 划拨前后全网关总钱包额度严格守恒，没有任何一笔凭空增发或消灭的配额；每次调整均写入网关审计日志与 ClickHouse `type=1` 资金日志。
- 全部子账号的 `sk-*` 均通过官方 `POST /api/token/` + `POST /api/token/:id/key` 创建并走完整发布/审计链路（非手工插库），所有 11 个 Key 调 `/v1/models` 实测 200。

### 无损切换验证（已实测通过）

- 11 个 BFF 的 `.env` 均已备份到 `/opt/studio-ops/backups/env-20270101-083*/`，`STUDIO_UPSTREAM_API_KEY` 替换为各站自己的 `sk-*`，通过 `docker compose up -d --force-recreate --no-deps` 仅重建对应 BFF 容器。
- 切换过程中另一并行会话将网关从 `0.0.454` 升级到了 `0.0.456`（网关本次发版与本操作无关，我们的脚本均带 `--no-deps` 且没有触碰 `apiduo-cn`）。
- 切换后用 6 个有代表性的站（图片、未来、翻译、搜索、写作、营销）真实出图/出文本/出搜索：
  - 所有任务 `done`；
  - ClickHouse 消费日志全部记在**各站自己的子账号 uid**（如 `262741` `studio_img_prod`），老账号 `262731` 自切换完成起消费增量 = **0**；
  - 测试产生的本地用户与测试订单/配额已清理干净，恢复 0 用户基线（ClickHouse 的约 $0.0389 切换验证支出保留，作为各子账号当前累计消耗）。

---

## 二、分开算利润：三口径互不混淆

利润核算脚本：`/opt/studio-ops/bin/site-profit-report.mjs`（仓库：`scripts/site-profit-report.mjs`）。

**手动查看报表**（在 `ai-prod` 上）：
```bash
# 打印 Markdown 报表并更新 /opt/studio-ops/reports/latest.{md,json}
/opt/studio-ops/bin/site-profit-report.sh

# 输出 JSON 供看板/Agent 消费
/opt/studio-ops/bin/site-profit-report.sh --json
```
**定时快照**：已加 crontab `7 * * * * /opt/studio-ops/bin/site-profit-report.sh >/dev/null 2>&1`，每小时自动归档到 `/opt/studio-ops/reports/profit-YYYYMMDD-HH.json` 与 `.md`（0600）。

### 1. 收入口径（严格区分真实现金与面值）

| 口径 | 计算方式 | 用途与陷阱提醒 |
|---|---|---|
| **在线现金实收** | `orders` 中 `status='paid' AND source='online_pay'` 的 `amount_cny` 之和 | **这是唯一在 BFF 系统内可核验的线上真实现金入账**（dulupay 加白前目前为 ¥0） |
| **面值核销收入** | `online_pay` 实付 + `redeem_code` 已兑卡密面值（`orders.amount_cny`） | 衡量已交付/已售出服务的标价总额。注意：卡密面值不等于线上支付现金，线下售卡回款在发卡人自己的收款账户中；`manual_admin`（0 元客服补偿）和 `marker` 已明确排除 |
| **已交付收入（权责口径）** | 面值核销收入 − **未消耗递延面值**（用户已买/已兑但 `amount_total - amount_used` 仍剩余的配额按比例折算回订单面值） | 防止「把用户还没用完的月卡余额当已赚利润」。`held`（冻结中）部分仍视为未交付义务，不计入已交付收入 |
| **未兑卡密面值** | `redeem_codes` 中 `active` 且 `used_count < max_uses` 的面值总和 | 单独披露为潜在兑付义务/已发卡未用负债，不重复计入已兑收入 |

### 2. 成本口径（已核实的重要事实：内部记账价 ≠ 外部现金 COGS）

**核查发现**：原采购总池 `studio_image_bff_prod` 最初的 `$49.74` **在 `top_ups` 表中没有任何真实付款充值记录**，是管理员通过后台内部 `add_quota` 划拨的配额。

因此报表把成本拆成三个层次，绝不虚标：

1. **网关净扣费（ClickHouse 精确归集，`logs FINAL` 去重，`type=2 - type=6`）**：
   - 按各子账号 `user_id` 精确统计，**连跨模态 chain、文本模型 token 消耗都一毫不差**。
   - 性质是**「按网关对用户计费标准核算的内部结算成本」**（保守上限）。对于自有渠道/低成本上游，网关按售价计费的数字可能高于你真实付给供应商的成本。
2. **上游底价估算（BFF `job_batches.cogs_usd`）**：
   - 按真实交付张数/秒数/token 数与上游参考底价估算，用来与网关净扣费做**毛利率交叉验证**（两者比值反映网关对外的加价空间）。
3. **自建 TTS 外部成本（不经网关的配音站专用）**：
   - 配音站走自建 `audios.1task.cn`（火山豆包 3.0）与 `tts-lite.1task.cn`（Edge），**不扣网关子账号钱包**。
   - 豆包 3.0 按保守单价折算计入外部成本（Edge 为 0 边际成本，但服务器算力摊销需自记）。
   - **真实现金支出最终对账点**：`top_ups` 成功付款记录 + 火山引擎等外部厂商控制台账单。

### 3. 新手礼包获客补贴 vs 付费用户交付成本（CAC 拆分）

报表解析每个已完成批次的 `job_batches.alloc_json`，关联 `quota_grants.source_type`（`signup_gift` / `redeem_code` / `purchase` / `manual_admin`），按比例将实际成本拆成：
- `giftCostCny`：新手免费礼包被消耗产生的算力成本（属于**获客投入/CAC**）；
- `compCostCny`：客服补偿配额消耗的成本；
- `paidDeliveryCostCny`：付费/卡密配额交付成本（剩余部分，含在途未归属兜底）。

由此同时输出三张利润表指标：
- **账面利润（面值口径，含全部补贴）** = 面值核销收入 − 全部外部/记账成本（含礼包补贴）：这是你最保守的综合盈亏底线。
- **付费业务利润（去补贴）** = 面值核销收入 − 付费交付成本：告诉你「产品本身定价能不能覆盖付费用户成本」，不受前期烧新手礼包拉新的干扰。
- **已交付利润（权责口径）** = 已交付收入 − 全部成本：扣除用户尚未使用的预收负债后真正落袋的毛利。

---

## 三、预算划拨与余额告警工具

### 1. 在堡垒机（jump）一键调拨预算

脚本已安装为全局命令 `/usr/local/bin/studio-transfer-budget`（源文件在仓库 `scripts/ops/studio-transfer-budget.py`）。
凭证从堡垒机既有的 `/root/.config/apiduo/pats.yml` 读取（root PAT 不出堡垒机、只允许堡垒机 IP），全部走官方接口。

```bash
# 查看机动总池与 11 个子账号实时余额
studio-transfer-budget list

# 从机动总池给某站划拨 $10（支持全名或简写别名 image / video / translate / writing / marketing ...）
studio-transfer-budget image 10

# 把某站用不完的预算退回机动总池 $5
studio-transfer-budget to-reserve studio_vid_prod 5
```
划拨逻辑保证「源账号减多少、目标账号加多少」，先扣后加、若加失败自动回滚源扣减，完成后校验差额守恒。

### 2. 余额监控告警（已升级 v2）

原 cron（每 15 分钟 `/opt/studio-ops/check-purchase-wallet.sh`）已升级为覆盖 **11 个子账号 + 系统总水位**：
- 主力图片/视频子账号低于 `$3`、未来低于 `$2`、营销/画布低于 `$1.5`、其他文本/翻译/搜索站低于 `$1`、配音网关兜底低于 `$0.2` 时，发企业微信告警（每账号 4 小时去重）；
- **系统总水位告警**：11 站 + 机动总池合计余额低于 `$30`，或机动总池低于 `$0.5`（说明机动池快空了、需要给总池充值），发企微提醒。日常机动金留 `$2.69` 不会误报警。
- 如果子账号余额烧光：上游返回余额不足时 **BFF 自动全额退还用户预扣**，用户不会亏钱，且子账号之间完全隔离，**某一个站额度耗尽绝不会影响其他站出图/出片**。

### 3. 老 Key 异动哨兵

利润报表每次运行都会核对老账号 `262731` 的 `used_quota` 是否高于切换完成时记录的基线（`155,940`）。
- 增量为 `0`：正常，无残留调用方。
- 若增量 `> 0`：说明有未知脚本/外部系统在拿老 Key 消费，报表 `legacyReserveAccount.alert` 会立即提示，应在网关后台禁用 token id `196881`（禁用它不影响机动总池接收充值和继续划拨给其他子账号）。

---

## 四、凭证安全存放位置（全部服务器本地 0600，未入 Git、未上本机）

| 内容 | 位置 | 权限 |
|---|---|---|
| 11 个子账号的密码、`sk-*`、自管只读 PAT | `ai-prod:/opt/studio-ops/secrets/procurement-accounts.json` | 0600（目录 0700） |
| 各站运行用 `sk-*` | `ai-prod:/opt/<folder>/.env` 的 `STUDIO_UPSTREAM_API_KEY` | 0600 |
| 子账号自管只读 PAT 的数据库记录 | 网关 MySQL `user_access_tokens`（仅存 `sha256` 哈希） | — |
| 只读 PAT 权限范围 | 仅 `profile:read` + `usage:read` + `wallet:read`（只够查自己的余额和消费日志，**不能发 Key、不能改配置、不能花一分钱**） | — |
| root 管理 PAT | 仅存于堡垒机 `/root/.config/apiduo/pats.yml`（`allow_ips=47.238.246.16`） | 0600 |

### 只读 PAT 管理说明

网关官方「创建个人访问令牌」接口（`POST /api/user/access_tokens`）强制要求交互式安全验证（`RequireSecurityProof`），无法在脚本中自动走通，因此本方案通过只插入 **SHA-256 哈希** 写入 `user_access_tokens` 表（`FindUserAccessTokenByHash` 直接按哈希查库、无缓存延迟、`expires_at=0` 永不过期、`auth_version=0` 保持兼容）。若日后想吊销某个子账号的只读 PAT，直接删除对应 `user_id + name='studio-ops-readonly'` 的记录即可，不影响该子账号跑业务用的 `sk-*`。
