# Coding Plan 订阅生效模型前缀并入后台通用前缀 0.0.414 上线记录（apiduo.cn）

> 2026-12-28 16:13–16:14 CST。发布 tag `apiduo-v0.0.414`（commit `6f98b7898`，push main 自动 patch 自增触发，CI run 52253766605，成功）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.414`（manifest digest `sha256:8f1078553c2d71ac271631fda6f7ef8c6dd578cfde832b7dc6640a36029393f5`，本地 image ID `sha256:030fac2c173e88672986cfc36083f306af698bcdf6d4cb6e8cef17ae179bb005`）。无 schema 变更。

## 上线内容

- 后台新增通用模型前缀（`coding_plan_setting.common_model_prefixes`）后，存量订阅无需重刷快照即自动生效：
  - 新增 `model.EffectiveSubscriptionModelPrefixes`：订阅生效前缀 = 后台通用前缀 ∪ 订阅快照 `coding_model_prefixes`。
  - 替换读取点：`/v1/models` 过滤与单模型可见性（`controller/apiduo_coding_plan_models.go`）、插件只读模型列表（`controller/plugin_read.go`）、请求准入模型闸门（`middleware/apiduo_coding_plan_gate.go`）、用户订阅视图（`controller/apiduo_coding_plan.go`）、生命周期巡检保护前缀（`model/model_lifecycle.go`）。
  - 快照保留购买时冻结的计划额外前缀与历史前缀：后台移除通用前缀不回收存量订阅已有可见模型（下架模型仍走停用 `coding` 分组能力行）。
  - 回归测试：`go test ./model/ -run CodingPlan`、`./middleware/ -run CodingPlan`、`./controller/ -run 'CodingPlan|ListModels|RetrieveModel'` 通过；`go build ./...`、markercheck 通过。
- **apiduo.cn 此前为 0.0.411**，本次升 0.0.414 同时带上 0.0.412（`plaza_hide_markup_badge` 加价票券开关，随后在 0.0.413 被 `plaza_hide_offer_display` 改名取代）、0.0.413（隐藏优惠展示开关，默认 false 显示，不改默认展示）、StepFun 图标映射 / 个人折扣文案 / 前端测试等提交；无 schema 迁移。

## 部署记录（apiduo.cn / ai-prod）

| 项 | 结果 |
| --- | --- |
| 备份 | `/www/backup/apiduo-cn/pre-0.0.414-20261228-161348`（compose/env/inspect/status-before/mysql dump） |
| 部署 | `/tmp/aiprod_upgrade_0406.sh 0.0.414` → `deploy-apiduo-cn.sh 0.0.414`，单实例重创 **31 s**（16:13:58–16:14:29 含拉镜像），断流约 2 s |
| 容器 | `apiduo-cn` healthy、restarts=0，镜像 `sha256:030fac2c…` |
| preflight | `OK=44 WARN=0 FAIL=0`（容器启动后首次 1 FAIL 为健康检查未转 healthy 前的瞬时项，复查清零） |
| 公网 | apiduo.cn `/api/status` 200 `version=0.0.414`、`coding_plan_enabled=true`；tokenplan.apiduo.cn `version=0.0.414`、`surface=coding` |
| 流量窗口 | 16:10 起 `apiduo.cn.log` 210 条、`tokenplan.apiduo.cn.log` 279 条，**0×5xx**；应用日志 panic/fatal 0 |

## 未动 / 回滚

- jieapi.cn（core-4）、tokenduo.cn、jieapi.com（core-1）本次未部署，仍为 0.0.411。
- 回滚：`/tmp/aiprod_upgrade_0406.sh 0.0.411`（或 `deploy-apiduo-cn.sh 0.0.411`）；本次为纯代码变更、无数据迁移，回退代码后读取口径恢复为只读订阅快照，数据不变。
