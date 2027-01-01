VERDICT: FIX_REQUIRED

### 高

1. **跨版本补偿会永久漏掉第 2,001 条起的候选批次。** [server/subscriptionWindow.mjs](/tmp/apiduo-studio-p0-fix/server/subscriptionWindow.mjs:222) 启动时只取 `LIMIT 2000`，候选条件也会命中已由新版正确结算的批次。若前 2,000 条都是正常记录，后面的旧版退款批次仍占用窗口。补偿成功后候选条件也不会变化，重启可以一直读到同一批。最小修复是按稳定键分页遍历，确保所有仍可能影响窗口余额的候选都被检查。
2. **重新启用已停用 SKU 可以绕过毛利护栏。** [server/siteConfigStore.mjs](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:599) 保存 `patch: { disabledPlanCodes: [] }` 时，先前停用的 SKU 会重新可售，但代码没有把它加入 `affectedCodes`。可先在停用状态保存亏本价格或促销，再仅修改停用清单启用该 SKU。后台也提交此字段。最小修复是比较保存前后的有效启用状态，把恢复可售的 SKU 加入检查。

### 中

3. **只保存首购配置也可能被既有促销拦截。** [server/siteConfigStore.mjs](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:629) `deepMerge` 保留未提及的折扣和加赠，`affectedCodes` 却把这些省略的键当作删除。已有经授权放行的亏本促销时，只提交 `promotions.firstPurchase` 也可能触发 `MARGIN_GUARD_BLOCKED`。最小修复是比较 `prevRaw.promotions` 与合并后的 `nextRaw.promotions`，只复核实际变化的 SKU。
4. **未来窗口探测漏掉包含端点的短活动或重叠。** [server/siteConfigStore.mjs](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:578) `inWindow` 包含起止毫秒。未来 `startsAt === endsAt` 时，`now`、`startsAt + 1`、`endsAt - 1` 全部落在活动外。两个促销只在端点重叠时，也会漏检叠加成本。最小修复是把未来的精确起止时刻纳入探测。
5. **`overrideReason` 只在部分路径完成严格校验。** [server/siteOpsRoutes.mjs](/tmp/apiduo-studio-p0-fix/server/siteOpsRoutes.mjs:279) 模型护栏调用前先做 `String(...)`，例如 `[1]` 会变成 `'1'` 并通过该层校验。[server/siteConfigStore.mjs](/tmp/apiduo-studio-p0-fix/server/siteConfigStore.mjs:674) `saveConfig` 只在自身产生 blockers 时要求非空并裁剪，审计写入又做一次字符串强转。纯模型护栏放行但 `saveConfig` 无自身 blockers 时，可以留下空理由。最小修复是传递原值，统一在强制放行入口校验并规范化，再把同一个值传到审计落库。
6. **跨版本回归测试依赖另一份本机仓库。** [server/tests/p0-billing-guards.test.mjs](/tmp/apiduo-studio-p0-fix/server/tests/p0-billing-guards.test.mjs:532) 测试写死 `/Users/macstudio/WorkBuddy/apiduo-studio-holdagg`，普通 checkout 或 CI 无法独立运行。最小修复是从当前仓库解析旧提交，或提供可随测试运行的旧版结算夹具。

### 首轮七项核实

| 项 | 结果 |
|---|---|
| 1. 回滚补偿 | 单条逻辑幂等。正常结算的 `holdSum + corrSum === captured`，差额为零。旧版全额实扣时差额也为零。旧版未结算的批次不参与扫描，后续由新版结算。`encodeURIComponent` 已编码冒号，后续 `replace` 冗余且无害。请求 ID 通过参数绑定写入。批量覆盖仍有高风险。 |
| 2. 负配额 | 原始配额映射的负值在清洗结果进入护栏前即被拒绝。仓库站点 SKU 只使用 `src_char`、`call_std`，后台新建 SKU 的其余配额走图片或视频专用字段。现有编辑器会回传已存的单位键，仓库内未发现 `tts_char`。 |
| 3. 毛利护栏 | `newPlans` 已纳入比对，合法高毛利套餐可通过。普通无关补丁和 `replace:true, patch:{}` 恢复默认配置不会触发这里的毛利拦截。恢复启售、首购补丁和未来端点仍有缺口。 |
| 4. 多 grant 分配 | 正式冻结直接消费模拟结果中的 `take` 和 `subId`。余额不足返回 402，冻结更新失败会使事务回滚。同订阅两笔各冻 50、实扣 80 时，每条 `captured` 受自身冻结额限制，结果是 `50 + 30`，冲正为 `0 - 20`，窗口净额为 80。 |
| 5. 每秒价 | 配置的未锁分辨率遍历 `vs.resolutions` 取最高每秒成本，锁定分辨率使用该档成本。 |
| 6. 结算扫描 | 窗口对账直接使用 `a.captured - a.amount`，该步骤无 SELECT。 |
| 7. 覆盖理由 | 套餐护栏的强制放行路径已拒绝非字符串和纯空白，并落裁剪后的值。模型路径仍有上文所列缺口。 |

对照了 `git diff 1fb39a4..HEAD` 与 `git diff main..HEAD` 的相关变更。只读 Node 验证中，单毫秒活动在 `[now, t+1, t-1, t]` 的输出为 `[false, false, false, true]`，两笔冻结的实扣与冲正分别为 `[50, 30]` 和 `[0, -20]`。完整回归套件会创建临时文件，本轮按只读约束未运行。