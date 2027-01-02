NO-GO

| 核查项 | 状态 | 依据 |
|---|---|---|
| 1. 启动钩子与 Cookie | 启动路径闭环，Cookie 文案未闭环 | `main.go:69,285,300,420–453` 确认网关先初始化，再经 `router/main.go:18–21` → `router/api-router.go:34` → `router/apiduo_routes.go:63`，最后监听。另有 `main.go:255–257` 的可选 pprof 监听和 `e2e/live/fakes/main.go:159,164` 的测试替身，均不承载网关路由。`git show` 确认 `sync-base` 含 `model/password_crypto.go`、不含 `router/apiduo_routes.go`。`service/auth_session.go:378–381` 确认空 Domain 时旧清理函数早退。 |
| 2. `RootAuth` 与原生批量校验 | Gin 链路闭环，批量校验未闭环 | Gin v1.9.1 `context.go:47,171–190`、`routergroup.go:243` 确认链长严格小于 63，先 `Abort` 后手调 `RootAuth` 时，内外层 `Next()` 都不会执行后续 handler。`gin.go:618–622` 只调用一次 `Next()`，随后写响应头并返回。`middleware/auth.go:55–103`、`audit.go:126–135`、`access_token_routes.go:157,438` 确认 Root、PAT `option:write` 和审计跳过机制。现有批量校验还有易支付合并视图语义，见问题 4。 |
| 3. GORM 写保护 | 未闭环 | 普通 `Save` 的隐式主键确实在 `gorm:update` 构建，`plaza_scene.go:127` 的简单表达式和 `apiduo_contact.go:361` 的结构体谓词均可按设计识别。三键进入原生普通写路径时，也确实先于 `FirstOrCreate` 和忽略错误的 `Save` 到达校验钩子（`model/option.go:269,343–356,412–444`、`model/passkey_option.go:101–104`）。键等价性和实际赋值覆盖仍有缺口，见问题 1、2。 |
| 4. 请求体合同与范围 | 恢复方案成立，认证前置顺序未闭环 | 闭式路由表、`maxBody+1` 和重建完整 `Request.Body` 修正了全站扫描、截断和原流关闭问题。`controller/login_verification.go:17–24,42–52,87–99` 确认 handler 直接读 Body。组守卫仍早于路由级限流，见问题 5。 |
| 5. Fail-closed 与登出 | 主分支成立，边界需补齐 | `model/auth_flow.go:217–236` 区分无效 flow 与存储错误。`controller/auth_session.go:47–94,196–203` 确认登出使用 `dashboardBearer` 和 `service.ParseAccessToken`，并有 refresh Cookie 回退分支。R2/R3 应明确空 `LoginMethod`、inactive 和无法确认 scope 的处理。 |
| 6. 五参调用、主键 CAS 与并发 | 调用成立，共享限额证明不成立 | 文档 137、200 五参一致，216 按预读主键 CAS。GORM v1.25.12 `finisher_api.go:620–677` 确认顶层 `Transaction` 接收 `opts ...*sql.TxOptions` 并传给 `BeginTx`。原生 RR 下，等待用户锁之后仍可能读到旧的会话计数，见问题 3。 |
| 7. 密码布尔值 | 设计闭环 | 文档 160 与 `model/option.go:494–501` 一致。历史值按 `value == "true"` 迁移，受管写入统一持久化精确字面值。 |
| 根 Host 守卫与合并预算 | 路由链和标记相邻性已核实 | `router/main.go:18–54` 的 API、Dashboard、Relay、MCP、Playground 和 Web 注册均在拟议挂点之后。SPA `NoRoute` 也合并根中间件（`router/web-router.go:21–25`、Gin `gin.go:293–315,648–656`）。Gin 自动斜杠重定向是独立分支，见问题 7。四组 `END/BEGIN` 分别在 `controller/midjourney.go:257–258`、`controller/subscription_payment_epay.go:339–340`、`model/channel.go:1306–1307`、`service/billing_session.go:476–477`，中间没有任何代码行。 |

### 剩余问题与可替换文字

1. **P1 · 文档 164、172–178 · MySQL 受管键识别漏掉重音等价键。** `ToLower(TrimRight(k, " "))` 只处理大小写和尾空格，`utf8mb4_unicode_ci` 同时忽略重音。应用可能把 MySQL 认作同一主键的输入判为普通键。`model/option.go:343–356` 的单键路径可继续写入，`model/apiduo_growth.go:666–671` 的 upsert 也按数据库主键比较。  
   **替换文字**　“受管键识别覆盖 `options.key` 在实际列排序规则下的全部等价键。HTTP、模型校验及 ORM 守卫使用统一判定。受控写只接受规范键名，并在三库验证大小写、尾空格、重音与组合字符的旧值和写入行为。” [MySQL 排序规则命名约定](https://dev.mysql.com/doc/refman/8.4/en/charset-collation-names.html)

2. **P1 · 文档 168–179 · ORM 守卫没有覆盖实际赋值形态。** 176 行只检查 `Dest` map 的 `key`/`Key`，但 GORM `callbacks/update.go:245–280` 在 `Dest` 与 `Model` 分离时也能从结构体生成主键赋值。`callbacks/create.go:228–238,349` 支持 map 创建和延迟展开 `UpdateAll`，`finisher_api.go:73–109` 的 `Save` 也可能回退到 `SkipHooks` upsert。另有现成的 `SetOptionRaw` 使用 `Columns=[key]`，这个字段指定冲突目标，真正的赋值只有 `DoUpdates=[value]`。  
   **替换文字**　“守卫按 `options` 目标表检查，放行已识别的点写形态。覆盖结构体、map、批量 Create、显式 `SET` 和 `Save` 回退 upsert。冲突目标 `Columns` 与实际赋值分开检查，未识别形态拒绝。固定使用已注册的写前回调，移除 170、179 行关于替换或移除原生回调的备选描述。”

3. **P1 · 文档 142、144、204、220 · 用户锁串行化了插入，原生 RR 的限额读取仍可能过期。** `model/auth_flow.go:250–269` 在取得用户锁前已普通读取 flow，建立 RR 快照。工作台占有用户锁并用完最后一个名额后，原生事务即使随后拿到用户锁，`model/login_verification.go:70–84` 的普通 `COUNT` 仍可能看不到这次提交。另有原生免 MFA 路径在事务外计数（`service/auth_session.go:63–89`、`model/user_session.go:135–141`）。  
   **替换文字**　“若活跃会话数和窗口签发数是共享硬上限，原生 MFA、原生免 MFA 和工作台签发均须在共同的用户级同步边界内读取最新计数并提交 INSERT。验收在只剩一个名额时控制事务交错，断言仅一次签发成功。原生按 `token_hash` 命中时同时考虑唯一二级索引项和聚簇记录，并用实际执行计划验证锁证明的前提。” [InnoDB 一致性读](https://dev.mysql.com/doc/refman/8.4/en/innodb-consistent-read.html)

4. **P2 · 文档 183、1078 · 混批校验与原生语义不等价。** `model/option.go:377–415` 先把本批易支付签名键叠加到当前配置，再调 `ValidateEpaySignOptionSet`，之后跳过签名部分的逐键校验。单独调用 `validateOptionValue` 会按当前配置逐项判断。该函数也是 `model` 私有符号，路由包无法直接调用。  
   **替换文字**　“在自有 `model` 文件实现受管混批入口。普通键沿用原生批量校验语义，先校验易支付签名的合并视图，再用 `validateOptionValueWith` 执行其余逐键检查。若暂不覆盖该配置组，密码策略与易支付签名键混批返回明确的 400，整批零写入。”

5. **P2 · 文档 117–128、1088 · 新查库发生在原生限流和 Origin 检查之前。** `router/api-router.go:94–104` 将这些控制挂在具体路由上。现方案的守卫可先查库并 `Abort`，因此被守卫拒绝的请求不会消耗原生认证专用限流预算。全局与认证专用限流分别配置（`middleware/rate-limit.go:199–225`）。  
   **替换文字**　“认证守卫在读取认证 body 或查询 flow/session 前执行相同的 Origin 检查及对应认证限流，每个请求只计费一次。R3 复用原生 Bearer 和 Cookie 提取语义。R2/R3 对空 `LoginMethod`、inactive 和存储错误分别给出终态，只有确认原生 scope 或确认凭据缺失才进入原生链。” [OWASP Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)

6. **P2 · 文档 52、107、1031、1062 · Cookie 名与零增量承诺仍有冲突。** 107 行同时允许补发 host-only 过期指令并规定只发显式父域指令，还写了 `new_api_session_hint`。实际名称是 `new_api_has_session`（`service/auth_session.go:16–20,378–385`）。Go 1.26 `net/http/cookie.go:280–290` 会去掉前导点，两种拼法序列化为相同 Domain。52 行还残留修改 `ValidateLoginSession` 的承诺。  
   **替换文字**　“切换期仅用显式 `Domain=apiduo.cn` 清理 `RefreshCookieName`（`Path=/api/user/auth`）及 `SessionHintCookieName`（`Path=/`），分别发送一条过期 Cookie。验证主域和各原生子域的新 host-only Cookie 均保留。原生 `ValidateLoginSession` 保持现状，隔离由独立签名域和认证入口守卫保证。” [OWASP Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)

7. **P2 · 文档 144、229、1088 · 修正最低版本探针、覆盖范围和预算比较。** MySQL 5.7.8 使用 `@@session.tx_isolation`，`transaction_isolation` 从 5.7.20 才加入。Gin `gin.go:192,624–631` 默认可在执行中间件链前返回斜杠重定向。预算四项中两项持平、两项下降。  
   **替换文字**　“MySQL 5.7.8 使用 `@@session.tx_isolation`，支持新变量的版本使用 `@@session.transaction_isolation`。Host 守卫覆盖匹配路由及 `NoRoute`；若拒绝策略也适用于自动重定向，须在路由分派前执行 Host 校验，或明确关闭自动重定向并测试。预算 `505 / 2479 / 28784 / 9003` 四项均未增加，其中块数和新增行数下降。” [MySQL 5.7.20 发布说明](https://dev.mysql.com/doc/relnotes/mysql/5.7/en/news-5-7-20.html)

只读复核确认 HEAD 为 `fdf2f8998`，`git diff --stat ad824267c..HEAD` 显示该区间仅改动两份文档。四组标记的相邻性已独立验证。`markercheck` 数字引用候选报告，本轮未重跑 `markercheck`、数据库矩阵或并发测试。