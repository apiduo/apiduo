---
- 时间: 2026-12-10 16:40 – 17:15 (GMT+8)
- 版本: 0.0.292 → 0.0.293
- 主机: ai-prod 210.121.44.245（经 bastion jump 47.238.246.16）
- 范围: 渠道 58/8001 复核确认的 9 条缺陷 + 两处既有竞态
---

## 发布

| 项 | 值 |
|---|---|
| 提交 | `ecd4d84bc`（功能）+ `a6395da29`（CI 修正） |
| tag | `apiduo-v0.0.293` |
| 镜像 digest | `sha256:351003d5924b4a1aecd3d10976873d8eab348a3eaf5a8e691a7082646239ca2c` |
| 部署 | `/opt/apiduo-cn/deploy-apiduo-cn.sh 0.0.293`，7 秒就绪 |

首次 tag 构建被 markercheck 拦下（logger 与一处测试的新增行没有标记块），补齐标记并把合并面预算
更新到 279/873/12605/4063（理由见 `.apiduo/merge-budget.txt`）后重建通过。tag 移到修正提交上重建。

## 上线前自检（preflight）

`OK=14 WARN=1 FAIL=2`。两个 FAIL 均为既有问题，与本次发布无关：

- `nginx -t` 失败：`grok.1task.cn` 证书文件缺失。部署流程不 reload nginx，不影响本次。
- CH 日志查询失败：preflight 自身的查询方式问题；直接 `SELECT count() FROM apiduo_cn_logs.logs`
  返回 1437447 行，链路正常。

## 端到端验收

### 只读面

| 检查 | 结果 |
|---|---|
| `/api/status` | 200，`success=true`，`version=0.0.293`，`setup=true` |
| `/api/models` | 200，74 个模型，`zenmux-banana-2.1` 在列 |
| `/api/pricing` | 200 |
| `/` `/pricing` `/console` | 全部 200，无 5xx |
| 前端首页 / 模型广场 / 模型详情 | BSK 截图正常，导航、卡片、价格表、指标齐全，页头显示 `0.0.293` |

### 出图链路

| 场景 | 结果 |
|---|---|
| 同步 `/v1/images/generations`（zenmux-banana-2.1，`response_format` 缺省） | 200，返回 `oss.s3ai.cn/cdn/apiduo/images/2026/12/10/…png`，同步改写正常 |
| 极简提示词 | 400 `invalid_request` + `upstream blocked this image: IMAGE_RECITATION` —— 第 8 条修复的行为，不再落成 502 |
| 异步 `/async/v1/images/generations` | 202 + `task_id`；轮询路径 `GET /v1/images/generations/<task_id>` |
| 异步转存（渠道 29 临时开启 `artifact_storage`） | `result_url` 变为 `oss.s3ai.cn/...jpg`，下载 200 / 361 KB / image/jpeg / 1344×576 |
| 异步遇到上游 HTML 错误页 | 任务 FAILURE，`private_data` 无存储地址 —— 第 8 条修复生效，错误页未被当图片转存 |

### 测试期间的环境变更（已全部还原）

- 令牌 116 `e2e-probe-3` 分组 `vip` → `default` → 还原 `vip`（`vip` 组无 zenmux 渠道，无法出图）。
- 渠道 29 `hailuo-image` 临时加 `settings.artifact_storage={enabled:true}` → 已 `JSON_REMOVE`，现为 `NULL`。

## 发现（非本次引入）

`oss.s3ai.cn` 有多个 A 记录：`189.24.93.172` 正常（403，端点活着），`189.24.93.121` 不可达
（`connection refused`）。Go 的 S3 客户端按 DNS 顺序取首个地址，命中坏 IP 即失败，
并触发目标冷却（15s 起、翻倍至 5min），期间所有转存静默跳过。

- 影响：转存是尽力而为的副作用，失败保留上游原链，任务状态与计费不受影响。
- 建议：给 `oss.s3ai.cn` 收敛 CNAME/DNS 轮换，或在 blobstore 侧给 PutObject 配 dial 级重试
  （换下一个解析地址）。不在本轮范围。

## 结论

0.0.293 已上线并稳定运行（容器 healthy、零 panic、连续 5 个端点 200）。9 条缺陷中的
8 条在线上得到行为验证；第 9 条按约定未做。
