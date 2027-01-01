# 独立站运营配置手册（定价 / 上架新模型 / 优惠活动 / 公告 —— 每站独立热配置）

> 上线时间：2027-01-01 09:35（UTC+8）
> 适用对象：全部 11 个 Studio BFF 工作台独立站（图像、未来、视频、翻译、搜索、写作、营销、画布、配音、音乐、3D）
> 核心能力：**每站独立配置、修改即生效（无需改代码、无需重启容器）、账本和配置严格隔离、前后端价格同源**。

---

## 一、最快上手：网页运营后台（推荐日常操作使用）

每个独立站都有自己的专属运营后台地址：

```
https://<本站域名>/admin
```
例如：
- 译桥翻译：`https://translate.apiduo.cn/admin`
- 绘屿图像：`https://image.apiduo.cn/admin`
- 爆款工场：`https://marketing.apiduo.cn/admin`

**登录方式**：输入本站 `STUDIO_ADMIN_TOKEN`（存于 `ai-prod:/opt/<folder>/.env`，每个站互不相同）。管理密钥只保存在当前浏览器标签页的 `sessionStorage`，关闭标签页即清除；后台操作使用本站独立凭证，**不可能误改到其它站**。

后台包含 6 个功能页签：
1. **套餐与定价**：
   - 修改任意套餐现价、划线原价、赠送积分、角标、描述、上架/下架开关；
   - **新增自定义套餐 SKU**：支持积分包或月卡，编码自定义（如 `vip_week_19`），立即出现在前台套餐页；
   - 「保存套餐配置并立即生效」即时上线；「先预检毛利（不落库）」只试算结果不改数据。
2. **模型上下架与单价**：
   - 三种上架策略：
     - `default`：按本站默认目录规则（与上线时一致）；
     - `whitelist`：只上架你勾选的模型（适合精选模型站）；
     - `all_except_disabled`：全上但屏蔽个别模型。
   - 单个模型独立覆盖：积分/张、积分/秒、积分/千字符、一口价积分（chain 流水线也支持按新总价缩放）、展示标题、价格文案。
   - **「从 apiduo 网关一键发现并上架新模型」**：点击「拉取网关新模型」会自动拉取网关最新 `model-catalog`，列出本站模态支持且成本契约明确的未上架模型，点「一键上架」后立即出现在前台工作台下拉框中，可直接跑任务！
3. **优惠活动**：
   - **限时套餐折扣**：填 SKU + 减免百分比（如 20 表示 8 折）+ 有效天数，到期自动恢复原价，前端自动显示「限时 8 折」标签与划线原价。
   - **首充加赠**：可设按首单积分百分比加赠（如 20%）或送固定积分，只对**在线支付首单**生效（卡密不参与，防批量买卡套赠金），内置多标签并发防双享保护。
   - **新手礼包限时加倍**：设倍数（如 2 倍、3 倍），只对**尚未领过新手礼包的新注册用户**生效，已领过礼包的老用户绝不重复补发。
4. **公告管理**：
   - 发布标题、正文、级别（`info` / `success` / `warning` / `important`）、置顶、展示天数；
   - 前台所有页面顶部显示可关闭公告横幅；`important` 或「置顶」公告还会触发弹窗，用户点击「我知道了」后按公告 ID 记忆不再弹出；
   - 支持一键停用、启停、删除，**只对当前站可见**。
5. **发卡与回款**：
   - 按套餐发卡或自定义赠送积分卡；
   - **支持填写「每张实际回款（¥）」**：例如套餐面值 ¥29 实际促销 ¥19.9 出售，填入 `19.9` 后，用户兑换时订单会同时记录面值 `amount_cny=29` 与实收 `actual_paid_cny=19.9`，并自动计入本站利润报表的「卡密实收回款」列！
6. **健康/导入导出/审计**：
   - 在线健康自检、复制当前完整配置、一键恢复默认套餐与模型配置（不影响用户账本和余额！）、导入 JSON 配置、最近 100 条修改审计记录。

---

## 二、安全与财务护栏（保证改不错、亏不了）

1. **前后端严格同源**：前台套餐页卡片 100% 从服务端 `/api/plans` 实时渲染，废除了原先打包死的 `sitePresets.json` 价格副本。在线支付金额由服务端按下单瞬间的价格计算并写进订单快照，浏览器传什么价格都不作数。
2. **成本毛利护栏（防手滑填错价亏穿）**：
   - 保存套餐价格、活动折扣或模型单价时，服务端自动按各池最高可抵扣模型成本上限、源字符/次数配额参考价、积分极端抵扣比例估算最坏成本。
   - 若发现**售价低于预估成本**或**模型单价低于上游成本**，默认拒绝保存并返回具体明细（HTTP 400，错误码 `MARGIN_GUARD_BLOCKED` / `MODEL_PRICE_MARGIN_BLOCKED`）。
   - 若确实是平台补贴活动，可在 API 请求中传 `forceOverride: true` 与 `overrideReason: "618 平台补贴活动"` 放行，系统会把理由写进审计日志。
   - 所有套餐折扣均强制折后价 ≥ ¥0.01，杜绝 0 元套餐被批量套现。
3. **乐观锁并发控制（409 Conflict）**：所有写接口支持 `expected_revision`。如果其他管理员已改过配置，返回 409 与当前最新 `currentRevision`，拒绝覆盖别人的修改（网页后台已内置自动刷新重试，连续点击保存/发公告不会冲突）。
4. **下单与发卡快照固化**：
   - 用户下单后即使后台立刻改价或下线活动，该笔已下单订单仍按下单时快照金额和配额履约；
   - 已发出的卡密即使对应套餐下架或改价，用户兑换时仍按发卡时的配额和回款快照兑现。
5. **首充防刷**：网关 `paid` 在线订单数、首充标记表 `site_ops_gift_flags`、以及「尚未支付的含首充标记的 pending 订单」三重校验，防止同时开多个支付页刷多份首充赠金；支付成功入账在单一事务中写标记，回调重放幂等。
6. **附带修复的原有关键 bug**（本次一起修好并加了回归测试）：
   - **在线支付漏发 `unitQuotas`**：原 `createPendingPaymentOrder` / `completeOnlinePaymentOrder` 漏存漏发 `src_char` 字符池、`call_std` 次数池等非积分/张数/秒数配额——开启在线支付后会导致买翻译/搜索/写作月卡的用户收不到主配额池！已修复并验证 12 万字符池精确到账。
   - **前端越权传价漏洞**：原 `/api/jobs` 非插件站会把前端 body 的 `params.pointCostOverride` 和 `__chainSteps` 直接传入引擎预扣（恶意用户可传 `pointCostOverride:1` 只花 1 积分跑昂贵模型）！已强制剥离非服务端来源的这两个保留字段，并加了安全测试。
   - **`quotaEligible=false` 纯积分文本模型预扣 0 报错**：已修复为按 `forceCreditOnly` 模式全额按积分补差。

---

## 三、Agent / 脚本自动化管理接口（Agent 友好契约）

所有接口都在**各站自己的域名/端口**下，鉴权统一用请求头 `x-studio-admin: <本站 STUDIO_ADMIN_TOKEN>`。

### 公开只读接口（无需登录，浏览器/终端直接访问）
- `GET /api/plans` → 返回本站当前有效 `plans` 字典、`priceTabs`、`priceTabLabels`、`cards`（前端直接渲染的同源卡片列表）、`promoSummary`、`revision`。
- `GET /api/announcements` → 当前生效中的公告数组。
- `GET /api/public-config` → 套餐卡片 + 公告 + 新手礼包（含活动加倍后数值与标签）汇总。
- `GET /api/studio-models` → 已应用上下架过滤和单价覆盖后的模型目录（前端工作台直接读取）。

### 管理端接口（需 `x-studio-admin`）
基础路径：`/api/admin/site-config`

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/admin/site-config/guide` 或 `/schema` | 查看接口说明与全部字段 Schema |
| `GET` | `/api/admin/site-config` | 获取当前 `revision`、合并配置 `config`、原始覆盖 `rawConfig`、有效套餐 `plans`/`cards`、生效模型、公告列表、毛利测算 `economics`、健康自检 `health` |
| `PUT` | `/api/admin/site-config` | 提交 `{ "patch": { ... }, "expected_revision": N, "preview": false }`。传 `preview: true` 时在临时内存 SQLite 中试算，**绝不污染正式库**，返回预检后的套餐价格、毛利和有效新手礼 |
| `POST` | `/api/admin/site-config/reset` | `{ "confirm": true, "resetAnnouncements": true, "expected_revision": N }` 清空热配置恢复出厂默认（不动账本余额） |
| `GET` | `/api/admin/site-config/health` | 健康自检（套餐数、模型数、公告数、有效新手礼、风险项） |
| `GET` | `/api/admin/site-config/audit` | 最近 100 条修改审计（含版本号、操作人、时间、变更字段、强制放行理由） |
| `GET` / `POST` | `/api/admin/site-config/discover` | `GET` 列出网关可上架候选模型；`POST {"model":"xxx","override":{...}}` 一键上架新模型 |
| `GET` / `POST` | `/api/admin/site-config/announcements` | 列出公告（`?all=1` 含停用项）/ 发布公告 |
| `PUT` / `DELETE` | `/api/admin/site-config/announcements/:id` | 修改/启停/删除公告 |
| `POST` | `/api/admin/redeem-codes` | 扩展参数：`actualPaidCny`（每张实收回款）、`amountCny`（面值覆盖）、`maxUses`（可用次数）、`expiresAt`（卡密有效期）、`customPlan`（自定义卡内配额对象） |

### `PUT /api/admin/site-config` 的 `patch` 结构示例

```json
{
  "patch": {
    "plans": {
      "tr_p29": {
        "priceCny": 24.9,
        "originalPriceCny": 29,
        "tag": "限时特惠",
        "extraPoints": 200
      },
      "tr_p199": { "enabled": false }
    },
    "newPlans": [
      {
        "code": "tr_week_19",
        "tab": "pass",
        "title": "译员周卡",
        "priceCny": 19,
        "planExpireDays": 7,
        "unitQuotas": { "src_char": { "basic": 40000 } },
        "pointPacks": []
      }
    ],
    "catalog": {
      "mode": "default",
      "disabledKeys": ["tr-llm"],
      "overrides": {
        "tr-fast": { "pointPerUnit": 0.02, "title": "极速翻译（特价）" }
      }
    },
    "promotions": {
      "planDiscounts": {
        "tr_p89": { "discountPct": 20, "endsAt": "2027-01-10T23:59:59+08:00", "campaign": "新年季" }
      },
      "extraBonusPct": {
        "tr_pt_99": { "bonusPct": 20, "endsAt": "2027-01-10T23:59:59+08:00" }
      },
      "firstPurchase": { "enabled": true, "bonusPct": 15, "label": "首充加赠 15%" },
      "giftBoost": { "enabled": true, "multiplier": 2, "endsAt": "2027-01-05T23:59:59+08:00", "label": "新人礼限时 2 倍" }
    }
  },
  "expected_revision": 12
}
```

### 各站默认配置隔离边界说明
- 每个站的 SQLite 数据库位于各自容器卷 `/opt/<folder>/data/ledger.sqlite`，热配置表 `site_ops_kv`、`site_ops_announcements`、`site_ops_audit`、`site_ops_gift_flags` 均建在**本站库内**。
- 站点之间**没有任何共享配置文件、没有任何跨站读写接口**（锁站模式 `STUDIO_LOCK_SITE_ID` 拒绝请求体里传其它 `siteId`）。
- **唯一共享的部分**只有「网关模型目录」（`/api/apiduo/model-catalog` 读的是统一上游有哪些模型可选），这符合你的架构铁律：底层共享网关与模型契约，上层商品、价格、活动、公告、账本各自独立。
- **配音站限制**：TTS 音色由上游服务（火山 3.0 已开通的 3 个音色 + Edge 15 个音色）决定，后台不支持从网关文本模型随意编造音色上架（防止用户选了模型却 400 报 `not enabled`），配音站仍只展示已实测可出声的音色；配音套餐定价、活动与公告同样完整支持热配。
- **音乐站与 3D 站**：当前上游无供给，继续保持预约页（不会开放假生成或假套餐），但这两站的公告系统可正常使用（比如发布内测进展通知）。

---

## 四、部署与回滚保障记录

- 本次 11 站采用无损滚动上线：部署前确认全矩阵在途任务数为 0 → 各站 SQLite 在线备份（`sqlite3 backup`）与 `dist`/`server-dist` 全量备份到 `/opt/studio-ops/backups/pre-hotconfig-20270101-093410`（另前两次备份在同目录 `090942`、`092926`）→ 逐站 `docker compose build -q && docker compose up -d --no-deps`（只重建本站 BFF 容器，绝不覆盖 `.env` 和 `docker-compose.yml`）。
- 部署后逐一核对 11 个容器内 `STUDIO_UPSTREAM_API_KEY` 仍然是各自的**独立采购子账号 Key**（11/11 一致）。
- 线上严格 TLS（证书验证开启）Playwright 浏览器 E2E 验证了：在 `/admin` 登录改价并发公告 → 前台 `/pricing` 显示新价与公告横幅 → 另一站价格与公告完全不受影响 → 测试完成后一键重置，11 站恢复干净默认状态。

---

## 附：2027-01-01 10:35 定价与模型热配深度加固（已全量上线）

针对「预扣、结算、前台展示必须三处同价」原则，完成了第二轮真实扣费链路核查与加固：

1. **预扣与结算严格同价（修复 5 处隐藏偏差）**：
   - 搜索站一口价（含流水线 `sr-answer`/深研）改 `pointCost` 后不再被次数池分支截胡，按权重等比分摊到各步骤，总预扣与结算捕获严格等于新总价；
   - 营销单工具（卖点/详情/社媒）与画布视频改 `pointCost`/`pointPerSecond` 后，前台 `priceHint`、预扣、结算捕获一致；
   - 未来工作台视频改 `pointPerSecond` 与文本设一口价 `pointCost`（含通过 `/discover` 上架的新文本模型），预扣与结算均按一口价，不再按 token 重算退款；
   - 配音站改 `pointPerUnit`（注意单位是「积分/字符」）按真实字符数精确扣积分；
   - 视频站/自定义池设「纯积分抵扣（`quotaEligible=false`）」时正确按秒×积分单价或字数×单价扣积分，修复了 `forceCreditOnly` 把毫秒当秒放大 1000 倍以及池冻结流水虚增的账务 bug。
2. **模型上下架闭环修复**：
   - 管理端新增未过滤完整目录 `data.models.raw`，已下架/白名单未勾选的模型在后台永远可见、可随时重新勾选；
   - 后台勾选判断与前台服务端完全一致；修复保存任一覆盖会把其它模型 `featured` 误清零的问题；
   - 传 `null` 清空单项价格覆盖立即恢复代码默认值，且不会被毛利护栏误判为「0 元亏本价」拦截。
3. **套餐池配额可直接在网页改**：每个套餐卡片新增「池配额数量」编辑器（出图张、视频秒、源字符、搜索次数，基础/进阶/旗舰分档），填 0 即清零该档且**不会与旧配额深合并残留**，保存后前台 `/api/plans` 卡片展示行与实发配额同步。
4. **毛利护栏只审「本次改动过的权益项」**：改模型单价、改某个 A 套餐、发公告时，不再被未改动的其它内置月卡误拦截；改价后自动同步提示文案 `priceHint` 与标题中的 `¥xx`。
5. **后台输入项按模型模态精准区分**：图片只显示「积分/张」、视频只显示「积分/秒」、翻译写作显示「积分/千源字符」、配音显示「积分/百字」（修复此前配音框把每字价放大 1000 倍显示的问题）、搜索显示「积分/次」或「一口价」。
