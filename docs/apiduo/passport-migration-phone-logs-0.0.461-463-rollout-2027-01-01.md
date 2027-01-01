# 存量用户渐进迁移到手机/微信 + Web 日志支持手机号查询 上线报告

日期：2027-01-01
线上版本：`apiduo.cn` = **`0.0.463`**（功能主体 `0.0.461`，弹窗避让热修 `0.0.463`，均含 `0.0.459/0.0.460/0.0.462` 并行主干祖先，已合入 `main`）。
状态：生产 preflight **OK=44 / WARN=0 / FAIL=0**，`healthy`、`restarts=0`、`OOM=false`；测试账号全部按精确 ID 清理，`users` 恢复测试前人数（127）；两个迁移开关均已恢复为 **关闭**。

## 一、实现内容

### 1. Web 日志查询与展示支持手机号（0 明文手机号落日志）
- `FindUserIDsByKeyword`（自有 `model/apiduo_user_lookup.go`）统一支持三类输入，同时打通消费日志筛选、任务日志/任务筛选及统计：
  - **完整手机号**（`138xxxxxxxx` 或 `+86138xxxxxxxx`）：`NormalizePhoneE164` → HMAC 盲索引 `subject_hash` 在 MySQL `user_identities` 精确点查（约 0.06ms），拿到 `user_id` 后下推 ClickHouse 按 `user_id` 过滤；
  - **尾号 / 掩码片段**（如 `8877`、`138****8877`）：匹配 `subject_masked` 并与 `users.id` 结果取并集，最多取 201 个（日志侧超过 200 报缩小范围提示）；
  - **原用户名 / 邮箱 / 昵称**：完全沿用原有逻辑；纯文本关键词不再额外查 `user_identities`（兼容未迁移 `user_identities` 的测试库）。
- `LogFilter.apply` 中 `username` 参数为手机号/尾号时同样解析为 `user_id` 集合过滤（不触发 ClickHouse `username` 字符串模糊全表扫）。
- 管理员日志列表（`FormatRootLogs` / `FormatAdminLogsForViewer`）在内存中把展示用 `username` 填为归属用户当前绑定的脱敏手机号（`+86xxx****xxxx`，每页 1 次索引批量查询 `WHERE provider='mobile' AND user_id IN (...)`）；**不改写数据库/ClickHouse 的 `logs.username` 字段，普通用户看自己日志的视图不变**。
- 日志筛选输入框提示文案通过自有 `web/src/i18n/apiduo/*.json` 覆盖层更新为「按手机号、用户名或邮箱筛选...」（7 语），0 上游代码行修改。

### 2. 存量密码账号渐进迁移到手机/微信（两个独立开关，均默认关闭）
后台「系统管理 → 手机号与微信登录」新增卡片「**存量密码账号渐进迁移到手机/微信**」：
1. `legacy_password_migration_enabled`（引导未绑手机号的老账号绑定手机号与微信）：
   - 登录后前端挂载 `PassportMigrationDialog`（挂在自有 `AuthenticatedSurfaceLayout`），分两步引导：第一步输入手机号+验证码+当前密码（或 2FA 码）确认绑定手机；第二步微信扫码关联微信（在新标签页打开微信授权，本页可显式点确认或自动检测已绑定状态）。
   - 用户可点「暂不绑定，下次提醒」关闭本次会话提醒；未绑定手机不受 `anonymous_phone_login_enabled=false` 影响（已登录会话发码本来就走 session 通道）。
2. `password_login_legacy_unbound_only`（已绑定手机号或微信的账号禁用密码登录）：
   - 密码哈希验证通过**之后**才检查（`service/login_verification.go` 的 `StartLoginVerification` 与 `CompleteLoginVerification` 两个收口点），密码错误返回统一「用户名或密码错误」，`code=PASSWORD_LOGIN_MIGRATED` 只在密码正确时返回，杜绝枚举「某账号是否已迁移」。
   - 尚未绑定手机号/微信的老账号**继续允许密码登录**作为迁移船票，不会把人锁在门外。
   - 后台保存接口继续沿用部分合并（merge-patch），前端旧缓存页面保存不会误改新开关。

### 3. 绑定手机保活与展示名 / 隐私底线
- **首次绑定手机号（`phone.bind`）不再强制踢下线**：服务端推进当前 `user_session` 的 `auth_version` 并通过 `acceptAuthRotation` 签发新 `access_token`（保持同一 `SID` 活跃），仅撤销其他旧会话；绑定后 `username` 不变、`display_name` 若为默认空值/`User XXXX` 自动设为脱敏手机号。
  - **换绑手机号（`phone.rebind`）保持原安全基线**：仍然撤销全部会话、要求重新登录。
- 新建手机号账号 `CreatePhoneUserWithTx` 的 `display_name` 默认用脱敏手机号（如 `138****8000`），`username` 仍为随机 `uXXXXXXXX`。
- 新增 GORM Create/Update 钩子（自有 `model/apiduo_user_identity.go` 内注册）**禁止把 `users.username` 设为大陆手机号**（返回 `ErrUsernameCannotBePhone`），从代码层面杜绝手机号明文进入 `users.username` 与消费日志。

### 4. 关于 ClickHouse `logs` 表性能（实测后坚持零 DDL）
在 1000 万行生产同构表上实测后决定**不改动 ClickHouse 表结构**：
- ClickHouse 普通 `PROJECTION` 在带 `FINAL` 的查询中不会被优化器选用（`EXPLAIN` 实测确认）；
- `ORDER BY` 改为 `user_id` 前置会拖慢管理员全局按时间查询，且需重建整张表（高停机风险）；
- 现有非稀疏 `FINAL` 按月切窗在 1000 万行下实测仅 **0.4s**，本次手机号先在 MySQL 解析成整数 `user_id` 再下推 CH，已是当前架构下最快且零风险的查询路径。

### 5. 真浏览器测试发现并修复的两个隐藏问题
1. **迁移弹窗与紧急公告弹窗叠开导致双弹窗互相 `inert` 无法点击**（`0.0.463` 修复）：迁移弹窗改为初始等待 1.6s，并在打开前检查当前是否存在已打开的 `dialog`，如有则每 1.2s 轮询等待其关闭后再弹出。线上真浏览器已验证：公告在顶层可正常关闭 → 迁移弹窗随后自动在最上层弹出 →「暂不绑定，下次提醒」点击正常关闭。
2. **既有测试接口路径与真实路由**：线上验证确认真实日志页路由为 `/usage-logs/common`，筛选框 placeholder 正常显示「按手机号、用户名或邮箱筛选...」。

## 二、测试与验证结果
- **本地测试**：新增 Go 单测覆盖「首次绑手机保活会话/撤销其他会话/换绑仍全踢下线」「密码退休开关开启后已绑手机禁密码登录、未绑老账号仍可用密码登录、错误密码不泄露迁移状态、2FA 中途退休/已签发 flow 均拒签」「禁止 username 写入大陆手机号、默认 display_name 脱敏手机号」「完整手机号/尾号/掩码查日志、列表脱敏手机号、统计金额同步收窄」；`TestApiduo*`、SQL 预算、PAT 覆盖、MCP、`markercheck`（`498/2456/28615/8964`）全绿；前端 `bun run typecheck` 0 错误、相关目录 lint 0 告警、7 语文案键集合一致。
- **线上接口 E2E（生产 `0.0.461`）**：迁移开关 merge-patch、未绑老账号密码登录放行、loopback 沙箱绑手机 `bound_continue` 保活同一 SID、绑后公网密码登录 403 `PASSWORD_LOGIN_MIGRATED`、错误密码不泄露、其他未绑老账号仍可密码登录（全部通过）；日志部分单独独立验证 **8/8 通过**（完整手机号查到 2 条精确记录、列表显示 `+86136****8877`、MySQL logs 明文手机号 0 行、`/api/log/stat` 金额精确收窄为 333、尾号 `8877` 命中、未绑手机号 `total=0`、ClickHouse 测试日志清零、用户数恢复）。
- **线上真浏览器 UI E2E（生产 `0.0.463`）**：后台设置页开关真实保存并即时热加载生效；真实日志页 `/usage-logs/common` 显示手机号筛选提示；开启迁移开关后临时老账号登录 → 紧急公告正常关闭 → 迁移引导弹窗在最上层自动弹出 → 点击「暂不绑定」关闭，全程无 JS pageerror。

## 三、线上当前配置与后续启用步骤（需要用户操作）
**当前线上两个迁移开关均保持关闭**，公网登录方式仍是密码登录（匿名手机号短信登录 `anonymous_phone_login_enabled=false`，未配置微信 AppID/AppSecret 和短信渠道真实凭据前不会自动改变）。

要正式迁移到「增量只保留手机与微信、存量引导绑定」，按以下顺序操作：
1. **先配齐凭据（后台「手机号与微信登录」页）**：
   - 填入微信网站应用 AppID / AppSecret 并保存（微信扫码入口自动出现在登录页第一位）；
   - 填入火山引擎短信凭据（或阿里云 PNVS 凭据），点击「发送测试短信」确认手机能收到验证码。
2. **开启老用户引导迁移**：打开「引导未绑手机号的老账号绑定手机号与微信」并保存（可保持「已绑定后禁用密码登录」**先关闭**观察 1–2 周）。
3. **观察老用户迁移进度**后，打开「已绑定手机号或微信的账号禁用密码登录」；确认绝大部分活跃用户已绑定手机/微信后，最后才在系统通用设置里把全局「允许密码登录」（`PasswordLoginEnabled`）和「允许密码注册」（`PasswordRegisterEnabled`）关掉（`PasswordRegisterEnabled` 现在就可以先关）。

## 四、证据文件
- `final_migration_dialog_clean.png`：迁移引导弹窗在顶层独立展示实拍；
- `logs_phone_search_clean.png`：管理员日志页手机号筛选框实拍；
- `mig_ui_final_clean.json`：线上浏览器断言结果 JSON。
