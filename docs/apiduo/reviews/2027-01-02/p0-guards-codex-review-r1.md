VERDICT: FIX_REQUIRED

审查范围为 `2fcb457..1fb39a4`。复现从 Git 对象加载目标提交，在内存 SQLite 中执行。工作区已有两处未提交的窗口结算改动，未纳入裁决。本次未修改文件。

## 高

1. **回滚期间结算网页任务会漏退订阅窗口，重新升级后也不会补退。** [ledgerDb.mjs:525](/tmp/apiduo-studio-p0-fix/server/ledgerDb.mjs:525) · [p2Readiness.mjs:50](/tmp/apiduo-studio-p0-fix/server/p2Readiness.mjs:50)
   - 新版网页预扣写入 `jwh:` → 切回 `2fcb457` → 用户取消或恢复任务触发旧版 `settleBatch`。旧版释放积分并写入 `settled_at`，遗漏 `jwc:`。内存复现中，**退款 100 积分，短窗仍占用 100**。切回新版后，恢复逻辑和结算幂等闸门都会跳过该批次。窗口源表与分钟桶会一起保留错误净额，P2 的两表比对无法发现它。
   - 最小修复是升级后对带 `windowKey` 的已结算批次按 `captured` 做一次幂等补偿，并验证回滚期间的取消与部分交付。如果回滚期间也必须维持窗口契约，旧部署还需要兼容写入或暂停网页订阅池扣费。裸回滚期间新提交的网页任务也会按旧规则漏记窗口。

2. **视频套餐可以用负配额冲低成本估算，实际仍发放正配额。** [siteConfigStore.mjs:194](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:194) · [siteConfigStore.mjs:709](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:709) · [ledgerDb.mjs:846](/tmp/apiduo-studio-p0-fix/server/ledgerDb.mjs:846)
   - 管理配置保存 → 套餐校验只检查配额字段的容器类型 → 成本估算累加有符号数量。内存复现中，整份导入售价 ¥1、`videoQuotas: {basic: 250, adv: -100}` 的 SKU 成功，估算成本为 **−¥2.92**。支付到账和卡密兑换都会跳过负数项，仍发放 250 秒基础池，按同一成本系数估算为 **¥21.90**。
   - 最小修复是在保存前逐档拒绝负值、非有限值和不支持的档位，成本估算与发放共用校验后的配额。

3. **套餐护栏漏检增量新增、加赠和定时促销。** [siteConfigStore.mjs:500](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:500) · [siteConfigStore.mjs:517](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:517) · [siteConfigStore.mjs:757](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:757)
   - `saveConfig` 的增量分支把 `newPlans` 加进待检查集合，随后又因 `touchedEconomics` 为假跳过。仅导入 `promotions.extraBonusPct` 时，基础 SKU 同样可能被跳过。内存复现分别保存了 **售价 ¥1、成本 ¥21.90** 的新增 SKU，以及**售价 ¥59、成本 ¥255** 的加赠 SKU。未来生效的九折减免也可保存，活动到期点开始按亏本价下单，无需再次经过管理配置写入。
   - 最小修复是以本次受影响的有效 SKU 为检查对象，覆盖新增、重新上架、`extraPoints` 与促销加赠，并在各活动生效区间计算最低毛利。空重置仍走默认恢复语义。

## 中

4. **同一订阅池持有多条 grant 时，可通过预检但只冻结部分积分。** [ledgerDb.mjs:462](/tmp/apiduo-studio-p0-fix/server/ledgerDb.mjs:462) · [ledgerDb.mjs:502](/tmp/apiduo-studio-p0-fix/server/ledgerDb.mjs:502) · [subscriptionWindow.mjs:128](/tmp/apiduo-studio-p0-fix/server/subscriptionWindow.mjs:128)
   - 网页预扣对每条 grant 独立估算，重复加总同一个订阅窗口。实际分配会扣减共享窗口，但循环结束后未检查 `creditLeft`。内存复现中，同一组两条 grant、窗口剩余 100、任务需 150，结果为 **账本声明冻结 150，实际冻结及结算均为 100**。普通订阅订单当前每单发一条 grant，触发条件是同组已有多条有效 grant。
   - 最小修复是按订阅组汇总预检容量，并在提交前要求 `creditLeft === 0`，不足则回滚冻结、窗口行和分钟桶。

5. **聚合站视频每秒价按默认分辨率过审，高清请求沿用同一价格。** [siteConfigStore.mjs:404](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:404) · [jobEngine.mjs:864](/tmp/apiduo-studio-p0-fix/server/jobEngine.mjs:864)
   - 管理端保存 `pointPerSecond` → 护栏按枚举首项估算 → 用户提交同模型的合法 `1080P` → 热配每秒价覆盖按分辨率计价。内存验证 `hailuo-video` 的 **8 积分/秒**通过校验。按这一路径，5 秒 `1080P` 收 40 积分，面值 **¥0.40**，上游估算成本 **¥1.21472**，全程无需填写补贴理由。
   - 最小修复是对统一每秒价使用该条目允许的最高分辨率成本。分辨率锁定的独立 SKU 可以继续按其固定规格校验。

6. **窗口结算在写事务里按每条订阅分配扫描两次短窗索引。** [subscriptionWindow.mjs:166](/tmp/apiduo-studio-p0-fix/server/subscriptionWindow.mjs:166) · [ledgerDb.mjs:592](/tmp/apiduo-studio-p0-fix/server/ledgerDb.mjs:592)
   - 完成、取消和失败退款都会按 `request_id` 查询 `jwh:` 与 `jwc:`。目标提交的 `EXPLAIN QUERY PLAN` 返回 `SCAN api_window_usage USING INDEX idx_api_win_sub_short_time`。即使全额实扣、无需冲正，也先执行两次扫描。保留窗口数据越多，SQLite 写事务占锁越久，会拖慢同库预扣和退款。
   - 最小修复是为在线结算直接使用同事务保存的 `amount`、`captured` 和 `winHeldAt` 计算差额，继续复用现有幂等闸门。跨版本补偿若需查历史事件，应走可索引查询。

## 低

7. **强制放行可留下空白理由。** [siteOpsRoutes.mjs:279](/tmp/apiduo-studio-p0-fix/server/siteOpsRoutes.mjs:279) · [siteConfigStore.mjs:552](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:552) · [siteConfigStore.mjs:564](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:564)
   - 理由先被转成字符串，校验时去空格，写审计时却截取原串。300 个空格后接文字可通过校验，落库的前 300 字符全为空格。对象也会被转成 `[object Object]` 并通过模型和套餐护栏。
   - 最小修复是要求输入为字符串，先 `trim()`，再用同一个归一化结果校验和落库。

## 已核查无问题与条件边界

- **A，同版本任务终态。** 网页 `submitJob` 和 API `reserveApi` 都在外层事务内完成预扣与 `saveBatchPlan`。已追踪的正常完成、失败、取消、链式跳过和重启恢复分支均先结算再写批次终态。`finalizeOrphanApiBatches` 扫超时的 `api_request_logs`，并补扫 `tool_key='api_sync'` 的旧 `jobs`。普通网页由 `recoverUnfinished` 接手。内存验证在窗口双写后主动抛错，冻结、窗口明细和分钟桶均回滚至 0。同版本重复结算早退发生在冲正已提交之后。
- **B，混扣与部分交付。** 旧结算同样按 `alloc` 顺序捕获。新排序使订阅池优先实扣，差额先退后面的通用池。内存验证订阅预扣 100、通用预扣 50、最终实扣 80 时，订阅实扣 80、通用实扣 0、短窗净占用 80。`a.captured = keep` 与实际业务扣费一致。若 grant 在冻结期间到期，`amount_used` 另含作废额度，窗口仍按实扣口径记录。
- **C，选池顺序。** 站点有订阅记录、用户无活跃订阅时，只有 `''` 池的赠送积分和普通网页积分包仍按到期时间优先，赠送优先只用于同到期时间。若用户另有 `topup`，会先用 `topup`。有活跃订阅且窗口已满的 rank 3 grant 会被跳过。无活跃快照的 `sub:` grant 若仍有可用余额，也排 rank 3，但会无窗口扣费。常规发放将订阅和 grant 设为同一到期时间，未确认生产数据存在这种孤儿余额。
- **D，空重置与秒单位。** `replace:true, patch:{}` 可保存，`/reset` 的理由校验也不会被触发。重置会恢复默认配置，撤掉自定义 SKU、下架标记、促销及目录覆盖，因此可能重新上架默认 SKU。视频成本以秒乘单秒成本和 7.3，发放时才转毫秒。
- **E，统计与请求 ID。** API 共享窗口函数与旧版运行算法等价，函数签名和注释有调整。旧窗口统计和维护清理按订阅、窗口类型及时间处理，能正确读取已有 `jwh:` / `jwc:` 净额。`recordApiWindowRefund` 从 API 请求日志取 `req_` ID 并追加 `:refund`，与网页前缀无冲突。既有 P1 回滚测试只覆盖普通积分与镜像回填，未覆盖带窗口预扣的未终态网页任务。
- **模态准入。** `/api/jobs` 对配置了非空 `allowedModalities` 的插件先校验入口模型，再调用 `prepareJob`。未发现插件仅凭实现 `prepareJob` 即可跳过入口检查的剩余路径。

## 验证范围

执行了 `git diff --check 2fcb457..1fb39a4`，未报告补丁问题。通过 `node --input-type=module -e` 从 Git 对象加载代码，完成上述内存用例和查询计划验证。未运行会创建临时文件的完整 HTTP、旧镜像回滚和视频交付测试，也未验证生产库的多 grant 分布或实际写锁延迟。