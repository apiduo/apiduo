# Token Plan 模型展示顺序（自定义 + 默认按发布时间/上架时间）0.0.402 上线记录

> 2026-12-25 10:12–10:18 CST。发布 tag `apiduo-v0.0.402`（commit `e3295fa98`，分支 `feat/coding-plan-model-order`）。
> 镜像 `ghcr.io/apiduo/apiduo:0.0.402`，index digest `sha256:415b7bcb7203a426bc6d757c16aaf0b64bb7a8f37be8197978e99a0049394bab`，
> image ID `sha256:fe687c7d12f991e9df50df5e625ddcbf0115eea59c85005fc56b31e5d9da91b2`（ai-prod / core-4 一致）。无 schema 变更。
> 上线范围：core-4（jieapi.cn / tokenduo.cn / chatfire.cn / test.jieapi.cn）与 apiduo.cn（含 tokenplan.apiduo.cn）；core-1（jieapi.com）未动，仍 0.0.401。

## 1. 功能

用户问「模型顺序怎么定义 / 可以自定义吗，默认按发布时间与上架时间排序」，按如下口径实现：

- **默认顺序**：模型发布时间 `release_date`（模型元数据，新的在前）；未填发布时间的模型退回平台上架时间
  `listed_at`（`models.created_time`）；再按上架时间、版本号比较（旧版兜底规则）与名称升序稳定排序。
  元数据沿用模型广场的解析规则（精确名 → 前缀 → 后缀 → 包含，最新记录优先），缺失元数据退回版本号排序。
- **自定义顺序**：`options` 表新增 `coding_plan_setting.model_order`（模型名数组，靠前优先）。
  - `GET /api/apiduo/admin/coding/plans` 返回 `model_order`；`PUT /api/apiduo/admin/coding/settings` 接受
    `{"model_order": [...]}`，传 `[]` 清空；响应回带 `model_order`。
  - 规范化/校验（后端 `NormalizeCodingPlanModelOrder` 与前端 `lib/model-order.ts` 同口径）：去空白、转小写、
    去重保序；最多 200 条、单个不超过 128 字符、禁止 `*` 与空白；非法值整单拒绝不覆盖旧值。
  - 生效规则：自定义列表内命中的模型按列表顺序排前；未列出模型（以及不在自定义列表中的路由模型）按默认顺序跟随。
    `model_options`、`common_models`、套餐 `coding_models`、公开接口 `/api/apiduo/coding-plans/public` 与落地页/控制台统一遵循。
- **后台 UI**（Token Plan 设置页新增「模型展示顺序」卡片）：多行文本每行一个模型名；「填入当前顺序」把当前生效顺序
  填进编辑框方便直接调整；实时显示「生效顺序：A → B → …」预览；「保存展示顺序」/「恢复默认顺序」；
  7 语 apiduo i18n 新增 11 条文案。公开目录接口无需新增字段。

### 实现位置

- 新增 `model/apiduo_coding_plan_model_order.go`：`CodingPlanModelOrderOptionKey`、`NormalizeCodingPlanModelOrder`、
  `GetCodingPlanModelOrder`、`GetCodingPlanModelListingInfo`（批量读发布时间/上架时间）。
- `model/apiduo_coding_plan_settings.go`：`CodingPlanSettingsUpdate.ModelOrder` 与原子写入。
- `controller/apiduo_coding_plan.go`：settings 接口字段/响应、`GET /plans` 返回 `model_order`、`codingPlanModelOptions`
  接入排序；`controller/apiduo_coding_plan_models.go`：`sortCodingPlanModels`（自定义 rank → freshness → listed_at → 版本 → 名称）。
- 前端：`lib/model-order.ts`（parse/validate/effective），`types.ts`、`api.ts`，`admin/coding-plan-settings-section.tsx` 卡片与 mutation，
  `web/src/i18n/apiduo/*.json` 7 语。
- `docs/apiduo/tokenplan-admin-api.md` 新增「模型展示顺序」章节。

### 线上默认顺序（0.0.402 生效后实测）

- tokenduo.cn / jieapi.cn（17 个通用模型）：`kimi-k3.2-flash`（2026-12-22）→ `minimax-m4-highspeed` / `deepseek-v4-flash` /
  `deepseek-v4.1-flash-1214` / `deepseek-flash`（2026-12-14，同发布日按版本号/名称兜底）→ `minimax-m4` → `glm-5.4` →
  `qwen4-max` → `hy4` → `kimi-k3.1-pro` → `minimax-m3.1-flash` → `mimo-v2.6-pro` → `glm-5.3-flashx` → `qwen3.8-flash` /
  `glm-5.3-flash` → `glm-5.3` → `kimi-k3`。
- apiduo.cn（15 个模型）：`deepseek-v4-1-flash-1214` / `deepseek-v4.1-flash-1214`（2026-12-14）→ `minimax-m4`（12-03）→
  `glm-5-4`（11-23）→ `qwen4-max`（11-16）→ `kimi-k3-1-pro` / `kimi-k3.1-pro`（10-23）→ `minimax-m3.1-flash`（10-19）→
  `deepseek-v4-1-flash-1017`（10-17）→ `glm-5-3-flash`（08-26）→ `kimi-k3`（07-16）→ `minimax-m3`（06-01）→
  `glm-5.3-flash`（08-26，无元数据行按上架时间/版本兜底）→ `qwen3.8-flash` 沉底（无 release_date 且 listed_at=0）。注：apiduo.cn 元数据仅 44/111 有 release_date。

## 2. 测试

- Go：新增 `TestCodingPlanModelOptionsDefaultOrderUsesReleaseAndListingTime`、`TestCodingPlanModelOrderCustomRoundTrip`、
  `TestNormalizeCodingPlanModelOrder`；`go test ./model -run 'TestNormalizeCodingPlanModelOrder|TestCodingPlan'` 与
  `go test ./controller -run CodingPlan` 全过（含既有 `TestCodingPlanModelOptionsUsesCodingGroupNewestFirst`）。
- 前端：`vitest run src/features/apiduo-coding-plan src/i18n/__tests__/apiduo-locales.test.ts` 30 文件 **470 通过**
  （新增 `lib/__tests__/model-order.test.ts` 7 例 + admin 设置页自定义顺序 2 例）；`bun check -b` 2970 文件 0 类型错误；
  `oxlint`/`oxfmt` 通过；`markercheck` 通过（合并面预算未变化，改动均为 apiduo 自有文件或新文件）。
- 生产往返验证（apiduo.cn，10:17）：`PUT /settings {"model_order":["qwen4-max","kimi-k3.1-pro"]}` 成功，公开
  `coding-plans/public` 的 `common_models` 与 Lite `coding_models` 前两位变为 `qwen4-max, kimi-k3.1-pro`；随后
  `{"model_order":[]}` 清空，恢复默认顺序（`deepseek-v4-1-flash-1214` 开头）。生产 `model_order` 现为 `[]`。

## 3. 上线过程

| 站点 | 结果 |
| --- | --- |
| apiduo.cn（ai-prod） | 备份 `/www/backup/apiduo-cn/pre-0.0.402-20261225-101234` → `deploy-apiduo-cn.sh 0.0.402` 10:12:34–10:12:56 单实例重创 **16 s**（含拉镜像），断流约 2 s；healthy、restarts=0、preflight `OK=44 WARN=0 FAIL=0`；窗口 10:12–10:18 `apiduo.cn.log` 11×200、`tokenplan.apiduo.cn.log` 8×200、**0×5xx** |
| jieapi.cn / tokenduo.cn / chatfire.cn（core-4） | 10:13:32 备份 `/www/backup/jieapi-cn-upgrade/402-20261225-101332`（mysql 768M）并停 `autoheal`；10:14:48 旧版 0.0.401 备槽 3002 接流并排空旧 worker（2 滞留 TERM）；主槽优雅停 **60 s**；10:16:18 主槽 0.0.402 就绪；10:16:21 回切 3000；10:16:27 排空（1 滞留 TERM）；10:16:5x 备槽 0.0.402 `Exited (0)`、autoheal 恢复 healthy |

- 终态：两地 `/api/status` 均 0.0.402（apiduo.cn full / tokenplan.apiduo.cn coding / jieapi.cn full / tokenduo.cn coding）；应用容器 image ID 均 `sha256:fe687c7d…`。
- core-4 窗口（10:14–10:18:30）：jieapi.cn 92 请求 **0×5xx**；tokenduo.cn 34 请求 0×5xx；chatfire.cn 1,118 请求中
  77×502 **全部来自 `47.92.249.40` 在 10:14:01–10:14:16**（本次 reload 10:14:48 之前），属既有应用层脉冲，切流后 0×5xx；
  test.jieapi.cn 0；三份 nginx error log upstream 失败 0；应用日志 panic/fatal 0。
- core-4 `/data/log_spool` 未核销 log gap 累计 **12 条**（`logReplayBlocked=true` 仍待人工核对）；本次 60 s 强制停新增 1 条。

## 4. 回滚

- apiduo.cn：`/opt/apiduo-cn/.env` 写 `APIDUO_IMAGE_TAG=0.0.401` 后 `compose -f docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn`（备份目录含 compose/env）。
- core-4：compose 两处 `image:` 改回 `0.0.401` 后按同流程滚动（旧版备槽 → 切 3002 → 停主槽 → 起 0.0.401 → 回切）；备份 `402-20261225-101332`。
- 配置层：`model_order` 为空即默认按发布时间/上架时间排序；恢复旧版本号排序需回滚应用镜像。
