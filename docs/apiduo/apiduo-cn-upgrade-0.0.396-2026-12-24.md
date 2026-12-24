# apiduo.cn（ai-prod）0.0.395 → 0.0.396 上线记录

> 2026-12-24 17:06–17:07 CST。仅 apiduo.cn（ai-prod）；core-4（jieapi.cn / tokenduo.cn / chatfire.cn / test.jieapi.cn）保持 0.0.395 未动。
> 0.0.396 = 0.0.395（生产代码线 `7ca7fac73`）+ `71f257f57` 页脚版权年份改模块级常量（`ea2b0d816` 的 cherry-pick，消除唯一 react purity lint 报错）。

## 发布
- tag `apiduo-v0.0.396`（分支 `release/apiduo-0.0.396`），Release run `51551135759` 成功；
  镜像 index digest `sha256:28927acef5557562a788a52fcece94a450f2d434e9c3e27a2087256cfa8c21c3`，本地 image ID `sha256:6969a8302a599735dc9c4040293a972e77893d754ba1c464952ad3bf69efd01e`。
  备注：首次 tag 因提交信息含 `[skip release]` 被 Release workflow 跳过（run 51550963327 skipped），amend 去掉该标记后重新打 tag 成功。
- 部署前：`apiduo-cn` 0.0.395 healthy；备份 `/www/backup/apiduo-cn/pre-0.0.396-20261224-170627/`（compose/deploy 脚本/app.env/compose.env/inspect/status-before/mysql.sql.gz 约 28M）。
- `deploy-apiduo-cn.sh 0.0.396` 17:06:27 开始，17:07:08 新容器启动（`started=2026-12-24T09:07:08Z`），17:07:10 健康检查通过（**36 s** 含拉镜像），17:07:40 healthy、restarts=0；无 schema 变更与迁移。

## 验证
- 本地 39047 / `https://apiduo.cn/api/status`（full）/ `https://tokenplan.apiduo.cn/api/status`（coding）均为 0.0.396；preflight `OK=44 WARN=0 FAIL=0`；应用日志 panic/fatal 0。
- 窗口（17:06:30–17:09:00）访问日志：`apiduo.cn.log` 1×200；`tokenplan.apiduo.cn.log` 3×200 + **3×502**（17:07:06–08 `POST /v1/messages?beta=true`，落在单实例重建的 2 秒空窗）；apiduo.cn error log 无 upstream 失败，tokenplan error log 记录 2 条（同属重建空窗）。
- 本次仅前端页脚年份写法与 lint 清理，页面输出不变；公开目录与登录/购买路径未触及。

## 回滚
- `/opt/apiduo-cn/.env` 写 `APIDUO_IMAGE_TAG=0.0.395` 后 `docker compose -f docker-compose.apiduo-cn.yml up -d --no-deps apiduo-cn`（或备份目录还原 compose/env）。

## 说明
- `origin/main` 已含该 lint 修复（`ea2b0d816`）但不含 0.0.394/0.0.395 的代码提交（`13a00f8f1`、`8faf911f6` 仍在各自分支），所以 0.0.396 仍从生产代码线发布，未从 main 构建。
- core-4 仍在 0.0.395，与 apiduo.cn 差这一条 lint 修复；如需一致可按 0.0.395 报告里的 rolling 流程升到 0.0.396。
