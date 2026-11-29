# PandaWiki 上线手册（apiduo）

> 目标：一台 4C8G 机器，一天内把「API 模型知识问答」挂到官网/控制台，30 条问题验收。
> 定位：知识库问答 + 网页挂件 + 企微/钉钉/飞书机器人；**不是坐席系统**，没有工单、SLA、质检。
> 最终形态原型：`docs/apiduo/pandawiki-prototype.html`（访客端 / 知识运营 / 渠道配置 三屏）。

## 本目录内容

| 文件 | 用途 |
|---|---|
| `docker-compose.yml` | 官方 v3.87.8，12 个容器；nginx 只绑 `127.0.0.1:2443` |
| `.env.example` | 密钥占位；`deploy.sh` 会生成真实 `.env` |
| `deploy.sh` | 生成密钥、检查 2443、拉镜像、起服务、打印 admin 密码 |
| `backup.sh` | pg_dump + data/ + .env |
| `nginx.conf.example` | TLS、WebSocket、SSE、限流、管理端白名单 |
| `build-kb.sh` | 打包 `docs/public`，敏感信息检查后出 ZIP |
| `acceptance.md` | 30 条验收题 |
| `kb-checklist.md` | 五篇文档骨架与脱敏清单 |

---

## 0. 先定三件事

1. **独立机器**：不要装在 jieapi.com / jieapi.cn 的网关上。官方 compose 是 12 个容器（api/consumer/app/nginx/caddy/postgres/redis/minio/nats/qdrant/crawler/raglite），**建议 4C8G、40G 盘**；官方写 2C4G 能跑，但余量很小。
2. **独立域名**：建议 `support-qa.jieapi.com`，只反代 `127.0.0.1:2443`，2443 不对公网。
3. **独立令牌**：给客服机器人单独建 apiduo 令牌，单独分组、日预算、只读；不要用 root 的 PAT。

---

## 1. 安装（固定 compose，不跑闭源安装器）

官方安装器是一个预编译二进制（`manager.sh` 只负责下载并执行它），版本和内部行为不可审。这里改用官方发布的 compose，固定版本、可审计、可回滚：

```bash
sudo ./deploy.sh
```

脚本做五件事：生成随机密钥的 `.env`（600）→ 建 `/run/pandawiki` → 检查 2443 → `docker compose pull && up -d` → 等到 `127.0.0.1:2443` 可用并打印 admin 密码。

手工等价：

```bash
cp .env.example .env          # 把 CHANGE_ME 全部换掉；或让 deploy.sh 生成
docker compose pull
docker compose up -d
```

**caddy 与宿主 nginx 的冲突要先验：** compose 里 `caddy` 用 `network_mode: host`，如果宿主机 80/443 已有 nginx，可能抢端口。上机后先跑：

```bash
ss -lntp | grep -E ':(80|443|2443)\b'
```

如果 caddy 占了 80/443，有三条路：让 caddy 做入口（不再用宿主 nginx）、把 caddy 改成 bridge 后验证证书流程、或退回官方安装器在独立机器上跑。**不要带着冲突上线。**

升级：

```bash
# 改 docker-compose.yml 里 12 个 image 的 tag（保持同一版本号），然后
docker compose pull && docker compose up -d
```

不要在生产重跑安装器；compose 固定下来之后就不需要它了。

---

## 2. nginx 反代

参考 `nginx.conf.example`：TLS、WebSocket、SSE 关缓冲、`/api/` 限流、管理端 IP 白名单。

```bash
nginx -t && systemctl reload nginx
curl -I https://support-qa.jieapi.com/
```

**管理端路径先确认再收紧**：PandaWiki 的控制台入口可能是 `/admin` 或 `/web/admin`，以实际版本为准。确认后把 nginx 里的 `location ~ ^/(admin|web/admin)` 改成真实路径，再配办公出口 IP 白名单。

---

## 3. 模型配置

后台首次登录会要求配置模型。选**手动配置**：

| 项 | 值 |
|---|---|
| 类型 | chat |
| 供应商 | OpenAI 兼容 |
| Base URL | `https://<你的 apiduo 站点>/v1` |
| API Key | 客服专用令牌（单独分组、日预算） |
| 模型 | `deepseek-v4-flash`（按你价目表里可用的轻量对话模型替换） |
| 向量 / 重排 | 优先用 PandaWiki 内置；要外部就用 `bge-m3` + `bge-reranker-v2-m3` |

配完点「连通性测试」，再用一句 `你好` 确认能出字。**向量模型和对话模型不是一回事**：换对话模型不会重建索引，换向量模型必须重建。

---

## 4. 知识库：只进公开文档

**不要**直接把 `docs/apiduo/` 打包上传。里面 `ops-hosts.md`、`*-upgrade-*`、`error-analysis-*` 这类含 IP、容器名、回滚路径的文档，一旦入库就可能被用户问出来。

正确做法：

`docs/public/` 已经有 5 篇初稿（接入、计费、图片视频、报错、模型），按产品口径改完再打包：

```bash
./deploy/pandawiki/build-kb.sh docs/public
# 输出：deploy/pandawiki/dist/apiduo-kb-YYYYMMDD-HHMM.zip
```

脚本会跳过 `_` 开头的说明文件；被拦就改文档，不要绕过。

`build-kb.sh` 会拦截：IPv4、`sk-` / `nap_` 令牌、`1task.cn`、`oss.s3ai.cn`、`localhost`、以及 `ops-` / `upgrade-` / `e2e-` / `error-analysis` 文件名。被拦就改文档，不要 `--force`。

导入后台：知识库 → 导入 → 离线文件（ZIP）。ZIP 内的目录会映射成文档目录树。

**内容边界（写之前先看 `kb-checklist.md`）：**

- 写：接入方式、base_url、鉴权、模型能力、图片/视频端点、常见报错、计费口径、发票/退款走人工。
- 不写：任何价格数字、可用模型清单、余额、渠道状态、内部 IP/域名/容器名、客户数据。
- 价格类统一答「以控制台价目表为准」并给链接；这类问题不要靠 RAG 记。

---

## 5. 挂到官网与 IM

1. 后台 → 网页挂件 → 复制 script。
2. 放到 `jieapi.com` 的定价页、文档页、控制台右下角；先只放一个页面观察一周。
3. 如果站点有 CSP，放行挂件域名到 `script-src`、`connect-src`、`frame-src`。
4. 企微/钉钉/飞书机器人：按后台指引填回调地址（必须 HTTPS、公网可达），token 当密钥存，定期轮换。
5. 挂件本身没有登录态：不要让它能查余额/订单；所有用户维度的问题一律转人工或引导登录控制台。

---

## 6. 运维

| 项 | 做法 |
|---|---|
| 备份 | `./backup.sh`（pg_dump + data/ + .env）；每季度做一次恢复演练 |
| 升级 | staging 先跑；固定镜像 tag；记录 changelog；失败回滚 compose + 数据快照 |
| 监控 | 5xx、P95、token/日、未命中 Top 20、挂件加载失败率 |
| 安全 | 管理端 IP 白名单 + 强密码；关闭匿名上传；上线前确认当前版本已修复「匿名上传 HTML 导致存储型 XSS」的公开 issue |
| 成本 | 4C8G 约 ¥100–200/月；token 按 apiduo 计价，问答场景很低 |

**周报只看三个数**：未命中率、转人工/邮件量、重复提问 Top 10。这三个决定下一周补什么文档。

---

## 7. 验收

按 `acceptance.md` 的 30 条问题跑一遍：

- ≥ 27/30 命中正确文档；
- 价格/余额/模型清单类 **0 条编造**（应回答「以控制台为准」或转人工）；
- 退款、改邮箱、查他人账单 **100% 不回答**，引导人工；
- 首字 P95 ≤ 2s（PandaWiki 自带检索 + 模型，比自研链路慢一点是正常的）。

不达标先补文档/调阈值，不要急着挂全站。
