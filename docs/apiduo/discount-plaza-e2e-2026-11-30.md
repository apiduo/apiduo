# 模型广场折扣：现场、根因与端到端判据

2026-11-30 · 本地基座（MySQL 8.2 + ClickHouse + 假上游，非 SQLite）· bsk 真实 Chrome

## 一句话结论

广场「看不到折扣」的直接原因是 **`web/dist` 构建产物里缺 `user_discount_ratios`
透传**：渲染代码在（`offPercent`、划线价都在），数据字段不在，`getGroupDiscountInfo`
永远拿到 `undefined`，页面静默无折扣。重建前端后恢复；同时补了一套 24 项的端到端判据
`deploy/local/e2e/discount_plaza_e2e.py`，覆盖写入、展开、渲染、真实扣费与涨价提示。

## 现场

- 后端链路正常：`/api/pricing`（root）返回
  `{"default":{"*":0.8,"mock-gpt":0.9},"vip":{"*":0.6,"mock-gpt":0.35}}`
- 旧产物：`grep -rl user_discount_ratios web/dist` 为 0；
  但 `offPercent` 命中 4 个 chunk、`price_changed_at` 命中 1 个 —— 渲染端在、数据端不在
- `web/dist` 被 `web/.gitignore` 忽略，是本地构建物，**无法从 git 回溯那次构建的输入**；
  能确定的只有「产物与当前源码不同步」。判断产物健康与否的判据是上面那条 grep，必须非空

## 配置（可复现）

通过接口写入，不走直接 UPDATE（`Normalize` 校验 + 用户缓存失效都在接口里）：

```
PUT /api/user/1/discounts
[
  {default, mock-gpt,      0.9},          # 专属价：-10%
  {vip,     mock-gpt,      0.35},         # -65%
  {vip,     *,             0.6},          # -40%
  {default, acme-pro,      0.5, until=昨天}, # 过期规则，必须被跳过
  {default, *,             0.8},          # 通配：-20%（广场首屏可见）
]
```

涨价场景不改折扣（`rate` 强制 0 < rate < 1），而是把 `GroupRatio.vip` 压到 `0.4`：
`0.6 / 0.4 = +50%`，验证资金敏感路径必须显式红色提示而不是静默按贵价展示。

## 验证矩阵（24 项，全绿）

| 段 | 断言 |
|---|---|
| 规则写入 | 5 条落库顺序一致；rate=1 / rate=0 / 空分组 / 21 条 全部被拒 |
| 展开 | 精确优先于通配（mock-gpt 0.9 而非 0.8）；过期规则被跳过（acme-pro 不出现 0.5）；vip 组两档都在 |
| 隔离 | 匿名 `user_discount_ratios=null`；公开 `/api/models` 不含折扣字段；未登录读折扣 401/403 |
| 扣费 | 真实请求（假上游 6/6 tokens，ratio 37.5）→ 预期 405，实测 405 = 450 × 0.9 |
| 渲染-全部 | 徽章 `-20%`，划线价存在（首屏 31 个 `<s>`） |
| 渲染-vip | `-65%` ×2（mock-gpt 输入/输出）+ `-40%` ×2 |
| 渲染-default | 搜 mock-gpt：`-10%` ×2（专属）+ `-20%` ×2（通配） |
| 涨价 | `+50%` 且 class 含 `destructive`，不是静默 |
| 还原 | 折扣规则与 GroupRatio 复原，重新渲染回到 `-40%` |

实测扣费一次：`88594713 → 88594308`，差 405。批量写库有 5s 窗口，脚本轮询到变化为止。

## 脚本

```bash
cd deploy/local/e2e
E2E_ROOT_PASSWORD=... python3 discount_plaza_e2e.py http://127.0.0.1:39047
```

默认端口是本地 compose 的 39047，与其它脚本的 3000（dev server 形态）不同，可传参覆盖。

脚本自己记录并还原折扣规则与 `GroupRatio`；改 `GroupRatio` 会触发价格快照
（`RecordModelPriceSnapshot` 按指纹变化插入），结束时按本次运行的时间窗删除，避免广场
出现假的涨跌标签。浏览器段缺 bsk 则跳过；扣费段优先 `E2E_TOKEN_KEY`，否则从库里读
root 的无限额度令牌。

## 坑

1. **root 会话上限**：本地反复登录累积 52 个 active `user_sessions`，登录返回
   `409 AUTH_SESSION_LIMIT`。测试前把该用户会话标 revoked（保留审计比 DELETE 好）。
2. **批量写库延迟**：`BATCH_UPDATE_ENABLED=true` 时 quota 5s 一批，读差值必须轮询，
   固定 sleep 1s 会读到未落库的旧值。
3. **React 受控输入**：bsk 的 `fill` 对这类表单会被拒；用 native value setter +
   `input`/`change` 事件填，再点 submit。
4. **公告弹窗**：登录后可能弹公告，挡住导航，需要先点「我已阅读」。
5. **改价的副作用**：`GroupRatio` 属于定价类 option，每次保存都写价格快照。
   测试脚本必须自己清理，否则广场的「最近更新」会出现一条假的涨跌。
6. **不要用对象引用做语义判据**：`/api/pricing` 是 JSON 新对象，前端曾因此整页回退源码
   （见 MEMORY-DETAIL 十二），折扣判断一律按字段值算。
