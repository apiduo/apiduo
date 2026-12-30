# 安全事件复盘总结、定时巡检方案与 apiduo 针对性对抗升级设计（2026-12-30）

> 代码核查基线：本地 `/Users/macstudio/WorkBuddy/apiduo` 当前工作区（线上 `core-4` 实例版本 `0.0.416`；部分代码在本地可能略领先，实施前以发版目标分支复核为准）。

---

## 一、历史安全事件复盘（2026-10 ～ 2026-12-30）

把散落的入侵事件按时间线拼起来看，**这不是几次孤立的攻击，而是同一类打法在不同资产上反复得手**：

| 时间 | 事件与入口 | 攻击者拿到的东西 | 为什么防线没拦住 |
|---|---|---|---|
| **2026-10-26 ~ 10-29**（持续至 12-30） | `ips-3` 若依 Java 应用 `chatfire-app`：`/common/download` 任意文件读取 + `/monitor/job` EL 注入、`/tool/gen` 导入 SQL。容器端口 `0.0.0.0:39200` 直接对公网开放 | 容器内任意命令执行（root）、读取日志与配置、以 Nacos 为跳板窃取配置 | 防线加在 nginx 上（10-27 拦截 `fileName` 穿越、12-07 封 `/tool/gen`），但**容器端口直接暴露公网，绕过 nginx 即全部失效**。11-25 给后端建了 `role_id=1` 账号；12-07 之后依然持续入侵 2 个月未被发现 |
| **2026-10-19 ~ 11-15**（11-15 发现并处置） | MinIO `cdn`/`files` 桶策略允许匿名 `PutObject` + `image-adapter` 按 URL 动态加载 Python 插件执行，且 `image-adapter` 直连端口 `8082` 公网开放、`ADAPTER_KEY` 为空 | `image-adapter` 容器内命令执行；`cdn` 桶被当 C2 死信箱（每 5s 一次心跳，28 小时 **19,899 次**）；用 `minio/miniominio` 弱口令获取全桶读写（含 `langfuse-event` 46 GB 用户数据） | **公网可写存储桶 + 动态加载远程代码插件 + 裸端口直连 + 弱口令/空密钥**。当时已封堵匿名写桶，但 MinIO 凭据与部分容器未彻底重建 |
| **2026-11-11 ~ 11-12 起**（期间多次） | `apiduo.cn` 自助安装页 `/api/setup` 暴露或未及时关闭，被攻击者抢先初始化写入 `role=100` 超管 | 新建 `role=100` 超管、获取初始高额度（`quota=1e8`） | 初始化锁状态依赖 DB 标记，存在可被抢先 setup 的窗口 |
| **2026-12-23 ~ 12-29**（12-29 定位并处置） | **`uid=1`（超管 `chatfire`）密码与 TOTP 种子双双泄露**：从非本人 IP（`204.76.203.144` 直连 + 4 个 Tor 出口 `37.114.50.18` 等）成功密码登录，并用 **真实 TOTP 验证码**连续通过 143 次 `/api/verify` | **171 次 `channel.key_view` 成功（HTTP 200）**，覆盖 **全部 167 个渠道（100%）**，下载 **2.76 MiB** 响应体，去重约 **25,951 个上游渠道 Key**（多 key 渠道整池拖走，含 78 个多 key 池） | ① 密码+TOTP 同时泄露（最符合同端失陷或钓鱼中转）；② **每次 `GetChannelKey` 只验单个渠道的 proof（与 `channel_id` 绑定），但没有「单用户单位时间取 Key 频率/数量配额与异常 IP 阻断」**——攻击者以每分钟数次的速度连续 30 分钟拉完 167 个渠道完全不触发拦截；③ **JWT 15 分钟有效期内不绑 IP**，攻击者中途切换 Tor 出口照常通过校验 |
| **2026-12-30**（17:24 发现，18:12 起止血） | `core-4` 宝塔站点 `10.0.0.0_39111` 把 ClickHouse HTTP `127.0.0.1:8123` 反代到公网 `39111`；CH `default` 密码为模板默认口令（`ChangeMe_*`）且 `host_ip = ::/0`；`39111` 自 **8-11** 建站即暴露 | **3,045 个公网 IP、20,711 个查询、返回约 380 GB 结果**（含全部 5 套库 `channels.key`、数万行 `tokens.key`、1.94 亿行次日志、`billing_statement_lines` 明细、118 个 MinIO 账单 Excel）；CH 内 `Executable` 字典命令执行后门；MySQL 被写入超管 `zz21931x`（uid=2001）；今天 15:18 用该超管调 `token.key_view_batch` 与 OAuth discovery SSRF | ① nginx 站点建完无「反向代理到数据库端口」审计，运维建了面板/工具站点把 SQL 端口直接暴露；② 部署模板密码未改；③ CH 默认 `access_management=1` 全能权限 |
| **2026-12-30 横向扩散** | 用 `board`（渠道看板）泄露的 `BOARD_TOKEN`（来自被攻陷的 Nacos）连入 `ai-prod`、`ips-3` 的公网 CH `9000`；另有 2 台**不在堡垒机资产清单内的机器**（旧 `core-3`、温州「天猫站」）曾使用同一套默认密码 | `ips-3` 的 `oneapi-master.tokens`（5,655 行次）被拉；跨机器内网互扫（`172.17.x`/`192.168.x` Redis、MySQL 9000 端口） | **运维清单外的机器无人巡检**；跨机器服务凭据复用；多个 Redis 实例容器内网未设密码 |

### 跨事件共性规律（第一性原理归因）
把上述 6 起事件拆开看，攻击技术其实很朴素，反复奏效的是 **4 个结构性缺口**：

1. **「绕过正门的直连口」比漏洞本身更致命**：6 起事件里有 4 起（若依 `39200`、看板 `39003`、`39111`、CH `9000`、早期 `image-adapter 8082`）都因为**容器或反代把数据库/后端管理端口映射到了 `0.0.0.0`**，使得在 nginx/网关层做的 IP 封禁、WAF、限流全部失效。**攻击者从不走你设防的正门。**
2. **凭据治理缺失**：模板默认密码不改（`ChangeMe_*`、`minio/miniominio`）、多套生产共用同一 root 密码、凭据明文集中存放在 `sites.json` 和 Nacos 配置中（一处泄露 = 全舰队失陷）、数据库 root 账号同时用于业务运行和工具连接。
3. **检测与响应是「事后人工排查」而不是「自动熔断」**：
   - 若依 RCE 从 **10 月 26 日持续到 12 月 30 日**（65 天），期间多次产生 502、上千张垃圾测试表、几十万次异常登录，无人告警；
   - `39111` 从 **8 月 11 日暴露到 12 月 30 日**（141 天）才被顺藤摸瓜查到；
   - 12-29 `uid=1` 在 6 小时内被从境外 IP 连发 171 次取 Key（其中还有连续失败的密集请求），业务系统自身没有任何自动限频、锁号或告警；
   - 每次都是客户反映「网站慢」才被动发现机器在跑攻击流量。
4. **应用本身对「拿到 Root 会话后」的横向破坏缺少二次约束**：`GetChannelKey` 明文原样返回渠道 Key；`channel.key.read` 只要求过单渠道 proof，没有总量配额和风控；`FetchCustomOAuthDiscovery` 等管理端调试接口未走 SSRF 防护 client；`channels.key` 在数据库里未加密存储（拿到 SQL 读权限即拿到全池明文 Key）。

---

## 二、要不要做定时巡检？——要，但必须分三层做，而且「机器巡检 + 外网探活 + 业务审计」缺一不可

### 为什么不能只做「机器内部扫描」
传统内网 `audit`/`lynis` 巡检只能看进程和配置，**看不出「在 nginx 封得好好的，但容器端口直接映射到公网」**（这次 4 起事件都是这个盲区），也**看不出数据库里被写入了一个隐藏超管账号或 `role_id=1` 角色绑定**。反过来，只做外网端口扫描又看不出 CH 里建了 `Executable` 后门字典。所以必须三层结合。

### 推荐的定时巡检体系（按执行频率分层）

| 层级 | 频率 | 检查内容（只读、无侵入） | 告警条件（直接推企业微信，复用现有 `alert-check.sh` 通道） | 成本 |
|---|---|---|---|---|
| **第 1 层：应用安全审计指标（跑在 apiduo 内部或 cron 直连只读副本）** | **每 5 分钟** | ① 窗口内 `channel.key_view` / `token.key_view` / `token.key_view_batch` 成功次数与**单账号/单 IP 调用速率**；② `role >= 10` 账号清单与 `user_role` 超管绑定快照哈希（对比基线）；③ 非白名单 IP 登录 Root 成功或 `/api/verify` 成功；④ `user.security_verify` 连续失败；⑤ `custom-oauth-provider/discovery`、渠道测试指向 `127.x/10.x/172.16.x/192.168.x/169.254.x` 的请求 | 任一异常立即告警（例如：非白名单 IP 取渠道 Key ≥1 次即 CRITICAL；单账号 10 分钟取 Key >10 个即 HIGH） | 极低（几条 SQL） |
| **第 2 层：外部视角端口与暴露面探测（关键：必须从非白名单机器发起）** | **每 15 分钟** | 从 `jump`（47.238.246.16）+ 1 台海外非白名单节点（如 `node-1`）+ 1 个国内节点，对全机队公网 IP（含 `hostname -I` 里的所有网卡 IP）扫描高风险端口：`3306/5432/6379/8123/9000/9001/2375/2376/1088/1080/888/8848/39000-39002/39111` + **所有容器 `docker port` 非 `127.0.0.1` 绑定的映射端口** + 所有 nginx `proxy_pass` 目标端口做「本机 loopback 通、公网 IP 不通」交叉校验 | 任何**新出现**的公网可达非 80/443 端口（对比白名单基线），或 `proxy_pass` 指向 `8123/9000/3306/6379` 的 nginx `location`，15 分钟内告警 | 低（TCP SYN connect 不登录） |
| **第 3 层：全量主机深度基线巡检（本报告采用的 21 台并发脚本改造版）** | **每天 1 次**（建议凌晨低峰 03:30） | ① SSH `authorized_keys` 公钥 SHA256 与基线比对；② Docker `Privileged` / `docker.sock` 挂载 / `CapAdd` / 非 `127.0.0.1` 端口绑定变化；③ CH 非 MergeTree/View 表、`system.dictionaries` 中非空项、`Executable`/`URL`/`MySQL` 引擎、`system.users` 的 `host_ip` 含 `::/0`；④ MySQL `role >= 10` 用户、`plugins` 表陌生 UDF、`mysql.user` 新增 `SUPER` 权限账号；⑤ Redis `MODULE LIST`、非预期 `replicaof`、`dir`/`dbfilename` 指向 `/etc/cron*` 或 `.ssh`；⑥ 异常进程名（`scan.sh`/`xmrig`/`chisel`/`frpc`/`stratum`）、`/tmp` `/dev/shm` 新落地脚本、crontab 变更、`/etc/ld.so.preload` 非空；⑦ **iptables 变更审计**（`INPUT` policy、`DOCKER-USER` 是否出现非内网 `9000`/`8123` 放行） | 与「已知安全基线 JSON」做 diff，任何非预期新增（如新用户、新公钥、新字典、新监听端口）当天告警 | 低（脚本运行 <15 秒/台，限制只读查询） |
| **每周资产对账（人工+自动）** | 每周一 | 对比域名解析记录（阿里云 DNS API 拉所有 A 记录）与堡垒机清单、Docker 运行机器清单。自动发现 `122.228.216.190`（天猫站）、`61.111.253.243`（旧 core-3）这类「DNS/反代还在指，但已不在 ansible 清单」的孤儿机器 | 发现清单外有 DNS 指向或反代指向的存活 IP | 极低 |

### 巡检落地的组织方式建议
- **不要只做被动告警**：对第 1、2 层中确定无疑的高危项，建议加**自动熔断动作**（如外网探测发现 CH `9000` 对公网开放且 CH 内出现非预期字典，或 `channel.key_view` 10 分钟超阈值 → 自动触发临时 iptables 封禁或调用运维接口吊销异常会话）。先跑 1~2 周「只告警不自动封」观察误报率，再开自动封禁。
- **巡检脚本本身的安全**：脚本里**不要硬编码 root 密码**；在目标机本地用 docker socket/本机 unix socket 取一次性连接，或放在 root-only（`0700`）目录下由本地 cron 读取。报告中严禁输出明文密码和 Key。
- **巡检项基线文件入库管理**：把「允许的监听端口、允许的 SSH 公钥指纹、允许的 CH 账号与网段、允许的 MySQL 超管列表」写进 Git 仓库（如 `deploy/security-baseline.yaml`），改配置必须先改基线，否则巡检报警。这样运维变更和入侵篡改就能自动区分开。

---

## 三、apiduo 针对性对抗更新方案（应用层代码改造，可排期开发）

基于刚才对本地代码库的逐文件核查，我把问题精确到了具体文件和函数。**这些改造的目标只有一个：即使攻击者再次拿到管理员会话或密码（甚至拿到数据库只读权限），他也拿不走或拿不全密钥池，且第一时间触发熔断。**

### 现状核查中确认的真实代码缺口

1. **`GetChannelKey`（`controller/channel.go:530`）明文返回整池 Key**
   - 渠道多 Key 以换行符存在 `channel.Key` 里，接口把整串 `channel.Key` 一次性原样返回（12-29 一次请求就返回过 **245 KB** 的 Key 池）；数据库里 `channels.key` 也是**明文存储**（`CRYPTO_SECRET` 目前只用于 HMAC 签名与缓存完整性校验，未用于加密渠道 Key 列）。
2. **`channel.key.read` 安全验证策略（`service/security_verification.go:365`）允许纯密码验证且无频率配额**
   - `securityVerificationPolicy` 的 `VerificationScopeChannelKeyRead` 分支直接落入空 `case`：当用户未绑 2FA/Passkey 时回退为 `password`；对已绑 2FA 的账号，每次校验一个 `channel_id` 换一个 proof 就能无上限重复 171 次。`CriticalRateLimit` 只是通用 IP 限流，防不住「换代理 IP 慢速分批拉全池」。
3. **`FetchCustomOAuthDiscovery`（`controller/custom_oauth.go:179`）确认存在 SSRF 防护缺失**
   - 代码直接用 `client := &http.Client{Timeout: 20 * time.Second}` 请求用户传入的 `wellKnownURL` / `issuerURL`，**没有调用项目已有的 `service.ValidateSSRFProtectedFetchURL` 或 `newProtectedFetchHTTPClient()`，也没有 `CheckRedirect` 校验**，且固定 20s 超时可并发探测内网端口。
4. **插件测试/预览接口（`FetchModels` / `CheckPluginKeys`）支持直接传 `BaseURL`**
   - `fetchModelsRequest` 和 `plugin_test` 相关接口允许请求体直接带 `BaseURL` 和 `Key`（不一定是已保存渠道）。如果下游走的是普通 HTTP client 而非 SSRF 保护 client，同样可被用来向内网发起带攻击者自定义 Header/Body 的请求。**实施前需再核查一遍所有 `&http.Client{` 裸构造点。**
5. **错误日志 `content` 写入库前脱敏规则太窄**
   - 项目已有 `MaskSensitiveErrorWithStatusCode`，但其中 `MaskSensitiveInfo`（`relaykit/relayconvert/kitutil/mask.go:25`）的正则 `maskApiKeyPattern` 只匹配 **`api_key:xxx` 这一种写法**（不匹配裸 `sk-...`、`Bearer xxx`、AWS `AKIA...`、阿里云 `LTAI...`、URL 路径中的 key，如 `/v1/models?key=...` 部分非 query 场景等）。
   - 本次攻击者专门写 SQL 在 `new_api_logs.logs.content` 和 MySQL `logs` 里用正则扫 `sk-`、`AKIA`、`LTAI`、JWT 和身份证号——说明**报错日志里确实可能残留上游返回的原样凭证或回显**。

### 针对性对抗更新清单（按 ROI 与优先级排序）

#### P0 级：改动小、直接斩断「批量拖 Key」和 SSRF（建议 1~2 天完成并发版）

**1. 给取渠道 Key 加「强验证 + 频率配额 + 异常 IP 熔断」三件套**
- **位置**：`service/security_verification.go`（`securityVerificationPolicy`）、`controller/channel.go`（`GetChannelKey`）、`middleware/secure_verification.go`。
- **改法**：
  - **强制硬件/动态因子**：`channel.key.read` 只要 Root 账号绑定了 Passkey 或 2FA，**禁用 `password` 单因子验证方式**（现在 `methods` 列表里如果有 2FA 其实不会回退 password，但要复核 `VerifySecurityInput` 是否只检查传入 method 是否在 options 内——需加显式白名单拒绝 `password`），未来可支持 Passkey 优先。
  - **每 proof 批量限额 + 单渠道部分返回**：把 `POST /api/channel/:id/key` 的返回改为支持 `offset/limit` 或「每次 proof 最多返回指定索引的子集（例如最多返回该渠道 5 把 Key，或要求前端勾选具体某一把 Key）」，后台平时只展示 Key 的掩码和指纹，确需查看某把 Key 才针对**单把 Key 指纹**发 proof。这样攻击者靠脚本循环 `channel_id=1..500` 会被严格卡住。
  - **Redis 计数配额（按 `user_id` 维度，不按 IP，防代理池绕过）**：
    - 单 Root 用户 **5 分钟最多取 10 个不同渠道 Key、1 小时最多 20 个**（正常运维手工查一两个渠道完全够用；要换全部 25,000 把 Key 属于批量运维，应走专门的「带冷却期的批量导出审批/离线导出文件」流程，绝不该用页面逐个点 171 次）。
    - 超限直接返回 **429 + `code=KEY_VIEW_QUOTA_EXCEEDED`**，并写 CRITICAL 安全审计事件 + 触发企业微信告警。
  - **绑定会话 IP 段风控**：Root 会话在 `POST /api/verify` 或调用 `GetChannelKey` 时，若当前请求 IP 与该会话 `user_sessions` 创建时的 `ip` 不同（或不在白名单网段），拒绝发放 `channel.key.read` proof（12-29 攻击者正是中途切到 Tor 出口 IP 用原 JWT 取 Key，加这一条就直接掐断 Tor 换出口）。

**2. 立即修复 `FetchCustomOAuthDiscovery` 及全部管理端裸 HTTP Client 的 SSRF**
- **位置**：`controller/custom_oauth.go:179` 替换为项目现成的 SSRF 保护 client（`service` 包里 `newProtectedFetchHTTPClient()` 的逻辑，导出或新增 `service.DoProtectedFetch(req)`），复用 `CheckRedirect` 对每一跳重定向做 IP 归属校验。
- **全局排查**：全仓 `grep "&http.Client{" controller/ service/ relay/` 逐个检查所有处理外部传入 URL（`base_url`、`proxy`、`well_known_url`、`webhook`、测试回调、图片/视频输入 URL）的地方是否走了受保护 client。
- **严格禁止重定向到内网**：特别防范「先给一个公网正常 URL，返回 302 跳转到 `http://169.254.169.254/`（云元数据）或 `http://127.0.0.1:8123/`」的经典绕过。

**3. 强化错误日志入库前的密钥正则脱敏**
- **位置**：`relaykit/relayconvert/kitutil/mask.go` 的 `MaskSensitiveInfo`（扩展正则）与 `model/log.go` 的 `RecordErrorLog`（兜底再过滤一次，覆盖非 `NewAPIError` 来源）。
- **补充匹配规则**（用成熟边界防止误伤普通文本）：
  - `sk-[A-Za-z0-9_-]{16,}`、`sk-proj-[A-Za-z0-9_-]{16,}`（保留前 4 位或完全替换为 `sk-***`）；
  - `AKIA[0-9A-Z]{16}`（AWS）、`LTAI[A-Za-z0-9]{12,}`（阿里云）；
  - `Bearer\s+[A-Za-z0-9._~+/=-]{16,}`（Authorization 头回显）；
  - `key=([A-Za-z0-9_-]{20,})`（query 参数或字符串内）；
  - `-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`（私钥块）。
- 注意：脱敏放在**写库前**做，而不是只在展示时做——这次攻击者绕过后台直接用 SQL 读的 ClickHouse 和 MySQL 原始表。

#### P1 级：防止凭据库失陷即全军覆没（建议 3~5 天设计实施）

**4. 渠道 Key 数据库列加密（Envelope Encryption，信封加密）**
- **现状**：`channels.key` 明文存储，DBA、备份文件、SQL 注入、ClickHouse `mysql()` 跨库、慢查询日志都能直接拿到明文 Key。
- **方案**：
  - 引入独立的密钥加密密钥 `CHANNEL_KEY_ENCRYPT_SECRET`（独立于 `CRYPTO_SECRET` 和 `SESSION_SECRET`，**切勿复用**），通过环境变量注入并支持通过 KMS/本地密钥文件托管。
  - 用 `AES-256-GCM` 加密 `channel.Key` 列（每行随机 nonce，密文带版本前缀如 `enc:v1:<nonce>:<ciphertext>`），在 `model/channel.go` 的读写钩子（`BeforeSave`/`AfterFind` 或统一封装 `EncryptChannelKey`/`DecryptChannelKey`）处理。
  - 迁移采用双读双写灰度：读取时若非 `enc:v1:` 前缀则按明文返回，下次保存或后台批量迁移任务逐步加密存量；运行时内存缓存（`InitChannelCache`）中按现有 Go `Channel` 结构体持明文供请求使用（不落 Redis 明文，或加密落 Redis）。
  - **收益**：即便下次数据库密码再泄露、攻击者再用 `mysql()` 拖走全库 `channels` 表，拿到的也只是密文；配合网络层防线形成真正的纵深防御。
  - 注意：`CRYPTO_SECRET` 不可换的铁律不受影响（新密钥独立变量，不复用）。

**5. Root 会话绑定与敏感操作的「主机指纹 / 白名单」策略**
- 提供系统选项：`root_sensitive_ip_allowlist`（管理员配置自己常用的办公 IP/CIDR 列表，如公司出口 `117.88.x.x` 与堡垒机 `47.238.246.16`）。
- 开启后：**非白名单 IP 的会话**（或最近 24 小时内首次出现的 IP）对 `/api/channel/:id/key`、`PUT /api/user/`（改密/改角色）、`POST /api/user_access_tokens`（签发 PAT）、修改 `options` 中的安全配置（改 `ServerAddress`、`Turnstile`、`SMTP`、OAuth 密钥、注册开关）**直接拒绝（即使持有密码+TOTP）**，除非通过预设的恢复流程。
- 同步支持「高权限会话空闲超时缩短」：普通用户会话保持原时长，Root 超管的 `channel.key.read` 类敏感 proof 有效期从现在的分钟级缩短到 **30~60 秒**，减少攻击者截获/中转后慢慢用的时间窗。

**6. 异常行为实时自防御模块（内置到 apiduo 中间件）**
- 在 `middleware` 增加一个轻量的 `SecurityAnomalyGuard`（用 Redis 滑窗计数，Redis 不可用时本地内存兜底）：
  - **批量探测行为识别**：同一账号/IP 在 1 分钟内请求 ≥20 个不同不存在资源的 ID（如扫 `/api/channel/1/key` 从 1 递增到 500 遇到 404/403）→ 临时封禁该会话/IP 15 分钟。
  - **异常注册探测**：单 IP 1 小时内注册 >3 个账号，或注册用户名匹配明显扫描器特征（仅作弱信号，配合行为打分）→ 触发强制验证码或限流。注意：不能简单一刀切禁注册，要保留业务开放注册的需求（遵守项目注册开关红线：`!self_use_mode_enabled && register_enabled !== false`）。
  - **审计即告警接口**：把 `channel.key_view`、`user.role_change`（提升用户角色）、`option.update` 中涉及 `CRYPTO`/`密码`/`2FA`/`Turnstile`/`支付` 的操作写审计的同时投递到异步告警队列，对接企业微信机器人（现在项目里已有企业微信告警脚本 cron，可直接复用 webhook）。

#### P2 级：补齐运维侧与代码侧协同（长期机制）
- **Root 初始化与用户迁移安全红线**：
  - 确认 `/api/setup` 初始化后 `setup` 标记在任何副本上全局生效（多实例部署用共享 DB 的 `setups` 表做原子行锁 `SELECT ... FOR UPDATE` 占位，防止新实例首次启动时 `setup` 状态内存未同步被并发抢注，11-12 历史踩过）。
- **日志查询与导出的权限隔离**：
  - 控制日志导出的最大时间跨度和频率，避免管理员会话被拿后一次性导出全部历史日志（攻击者 12-29 用 Root 会话不带时间范围拉全量日志直接超时，已暴露这个意图）。

---

## 四、实施路线图建议（按时间窗口切分，互不冲突）

| 阶段 | 时间窗口 | 内容 | 风险与停机影响 |
|---|---|---|---|
| **阶段 0：应急收尾**（最优先） | 今晚或明早低峰，15–30 分钟维护窗口 | 轮换已泄露的 CH `default`、MySQL `root`、`board_ro`、MinIO、Redis 密码（同步业务 `LOG_SQL_DSN`/`SQL_DSN`），`users.d` 写回宿主机挂载；推进上游渠道 Key 轮换（12-29 起一直未换！） | 需短暂重启主应用容器（`jieapi-cn-apiduo` 等）加载新 DSN，切流无损需双实例滚动 |
| **阶段 1：立即可上的定时巡检** | 1~2 天内（纯运维侧，不改 apiduo 代码） | 先把本文「第 1 层（5 分钟审计指标查询）+ 第 2 层（15 分钟外部非白名单端口探测）+ 第 3 层（每日深度基线 diff）」跑起来接企业微信机器人。不依赖发版，零业务风险，马上补上「出了事几周后才发现」的盲区 | 只读查询与外部 TCP connect，无业务影响 |
| **阶段 2：apiduo 安全对抗第一批代码发版** | 2~3 天内完成开发测试 | 上文 P0 全部 3 项（`channel.key.read` 配额+强制 2FA+IP 绑定、`FetchCustomOAuthDiscovery` 等 SSRF 保护 client 收口、错误日志写库前强正则脱敏）+ 全套回归测试（含重定向 SSRF 绕过测试、配额绕过测试、多 key 截断测试） | 随正常发版流程，无数据库结构变更，可秒级回滚 |
| **阶段 3：纵深防御加固发版** | 1~2 周（充分测试后） | 渠道 Key 列加密（信封加密，独立新环境变量 `CHANNEL_KEY_ENCRYPT_SECRET`）、Root 敏感操作 IP 白名单开关、`SecurityAnomalyGuard` 异常行为自熔断、定时巡检「只告警」平稳运行后开启「高危自动熔断」 | 涉及存量数据后台加密迁移（幂等、可分批、可回滚），需充分测试多实例缓存一致性 |
