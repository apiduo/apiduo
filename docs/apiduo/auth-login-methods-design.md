# 登录/注册改造：手机验证码与微信登录

> **【已被取代】** 2026-12-30 起请以 `docs/apiduo/phone-wechat-auth-solution-2026-12-30.md` 为准（含最新代码核查、旧稿勘误、Login CSRF 防护、step-up 闭环与 ASVS 5.0.0 对照）。
> 状态：历史设计稿（未动代码；部分前提如验证码 Redis 存储、注册入口隐藏、邮箱无唯一保护已与当前代码不符）
> 日期：2026-11-30
> 关联：`web/src/features/apiduo-login/`、`web/src/features/auth/`、`controller/user.go`、`service/auth_session*`
> 原型：`docs/apiduo/assets/auth-login-methods-prototype.html`

---

## 1. 结论

三件事，按优先级：

1. **页面没有消失，是入口被开关隐藏了。** `jieapi.com` 的 `self_use_mode_enabled=true`，
   `jieapi.cn` 的 `register_enabled=false`；注册链接的渲染条件是
   `!self_use_mode_enabled && register_enabled !== false`，两个站各命中一半，所以都看不到「注册」。
   登录页本身仍在（`/(auth)/sign-in` 返回 200，组件为 `ApiduoSignIn`）。
2. **手机验证码登录是当前性价比最高的补口。** 它同时解决三个问题：国内用户不记用户名、
   满足实名制最低要求、给微信登录兜底（微信拿不到手机号）。
3. **微信登录要区分四种形态，不能笼统说「接微信」。** PC 扫码必须走开放平台「网站应用」，
   需要企业资质 + 300 元/年认证 + 备案域名；公众号扫码回码是现有实现，体验差但零资质。
   选型错了会白等审核。

---

## 2. 现象与根因

### 2.1 证据

代码侧：

| 项 | 位置 | 结论 |
| --- | --- | --- |
| 登录路由 | `web/src/routes/(auth)/sign-in.tsx` | 存在，组件为 `ApiduoSignIn` |
| 注册路由 | `web/src/routes/(auth)/sign-up.tsx` | 存在 |
| `/register` | `web/src/routes/(auth)/register.tsx` | 客户端重定向到 `/sign-up`，不是丢失 |
| 注册链接渲染条件 | `web/src/features/apiduo-login/index.tsx:290` | `!self_use_mode_enabled && register_enabled !== false` |

线上 `/api/status` 实测（2026-11-30）：

| 站点 | `register_enabled` | `password_register_enabled` | `self_use_mode_enabled` | 结果 |
| --- | --- | --- | --- | --- |
| `jieapi.com` | `true` | `true` | **`true`** | 注册链接被自用模式隐藏 |
| `jieapi.cn` | **`false`** | `false` | `false` | 注册链接被注册开关隐藏 |

两个站同时表现成「登录注册页没了」，但成因不同：一个是被自用模式连带，一个是被注册开关关掉。

### 2.2 立即恢复（无需改代码）

- `jieapi.com`：后台「系统设置 → 通用设置 → 系统行为 → 自用模式」关闭。
  对应 `operation_setting.SelfUseModeEnabled`，status 字段 `self_use_mode_enabled`。
- `jieapi.cn`：后台「系统设置 → 认证设置」打开「允许注册」（`RegisterEnabled`）与
  「允许密码注册」（`PasswordRegisterEnabled`）。

### 2.3 第二处缺口：注册页没有前端守卫

`web/src/features/auth/sign-up/index.tsx` 不读 `register_enabled`，`SignUpForm` 也不读。
即直接访问 `/sign-up` 时，表单照常渲染，只有提交到 `/api/user/register` 才被
`common.RegisterEnabled` 拦下并提示「已被管理员关闭」。

这解释了另一种观感：「页面明明在，但点了没反应」。
而且 `RegisterEnabled` 与 `PasswordRegisterEnabled` 是 **AND** 关系：

```go
if !common.RegisterEnabled { ... }
if !common.PasswordRegisterEnabled { ... }
```

只打开前者、忘了后者，注册页能填能点，提交时才报「请使用第三方账号验证」。
后台这两个开关在同一个 section，但语义没有在界面上区分，是配置事故的高发点。

建议：注册页在 `beforeLoad` 或组件入口读 `register_enabled`，关闭时直接渲染
「注册暂未开放」态并提供返回登录，而不是让用户填完才失败。

### 2.4 一个应当修掉的语义耦合

`self_use_mode` 的本意是「单用户自用，不对外运营」，现在被复用来隐藏注册入口。
这导致「关掉自用模式」这种与注册无关的操作，会意外影响注册可见性。

建议：注册入口只由 `register_enabled` 决定，自用模式只影响计费展示与运营模块。
改动是一行条件，但必须包在 `APIDUO:` 标记块内，否则 markercheck 会拦。

---

## 3. 目标与非目标

**目标**

- 手机号 + 短信验证码登录、注册（国内主路径）
- 微信扫码登录（PC）、微信内 H5 授权（移动端）、小程序登录（有则接）
- 已登录用户绑定 / 换绑手机号与微信
- 保留现有全部登录方式：密码、Passkey、GitHub、Discord、OIDC、LinuxDO、Telegram、公众号回码
- 后台可逐项开关，未配置时不显示入口（不给用户「点了报错」的按钮）

**非目标**

- 不做手机号 + 密码的「新密码体系」，密码仍走现有 `users.password`
- 不改动 `relaykit/` 与 `/v1` 任何协议
- 不做企业 SSO / SAML
- 不做游客模式

---

## 4. 核心设计原则

这五条决定了后面所有取舍，先立住。

### 4.1 会话签发只有一个出口

现有链路：`Login` → `user.ValidateAndFill()` → `setupLogin()` →
`service.StartLoginVerification()`（2FA/Passkey 挑战）→ `service.CreateLoginSession()` →
`WriteRefreshCookie()`。

**任何新登录方式在完成身份认证后，只能调用 `setupLogin`，不得自己签发会话。**
一旦绕过，2FA、`AuthVersion` 失效、会话审计、`LastLoginAt` 全部失守。
这是第一性原理：认证是「你是谁」，会话是「这次访问凭什么被信任」，两者不是一件事。

### 4.2 验证码是短期凭证，不是密码

- 存 Redis，TTL 300 秒，一次性消费（`GETDEL` 语义）
- 失败计数独立 key，5 次即焚
- 绝不落 MySQL、绝不进日志、绝不出现在响应体（开发环境回显需显式开关且仅非生产）
- 无 Redis 时该功能直接不可用，**不允许退化为进程内存**：多实例下验证码会互相看不见，
  表现为「随机登录失败」，是比不可用更糟的故障

### 4.3 新身份进新表，旧列不动

见第 5 节。这是控制回归面的关键。

### 4.4 发码接口本身就是攻击面

短信是唯一「一次请求产生真实金钱成本」的匿名接口。风控不是加固项，是功能的一部分。
没有三层限流 + 人机校验的短信登录，等于对外开放一个按条计费的打款机。

### 4.5 账号合并只认「已验证的强身份」

- 手机号：短信验证通过才算强身份，可合并
- 微信：只做登录，不做合并依据（开放平台不返回手机号）
- 邮箱：本项目 `users.email` 无唯一约束，**永远不能作为合并依据**（会造成账号接管）

---

## 5. 身份模型

### 5.1 现状

`model.User` 把登录方式做成列：`github_id`、`discord_id`、`oidc_id`、`wechat_id`、
`telegram_id`、`linux_do_id`，外加 `password` 与 `passkey_credentials` 表。
新增一种方式就要加一列，并且 `model.userBindColumns` 白名单、
`AccountLoginMethods` 快照、解绑时的「最后一个登录方式」判定都要同步改。

### 5.2 方案：新表承载新 provider，旧列只读兼容

```sql
CREATE TABLE user_identities (
  id            BIGINT PRIMARY KEY AUTO_INCREMENT,
  user_id       BIGINT NOT NULL,
  provider      VARCHAR(32)  NOT NULL,   -- mobile | wechat_open | wechat_mp | wechat_mini
  subject       VARCHAR(191) NOT NULL,   -- E.164 手机号，或 openid/unionid
  union_id      VARCHAR(191) NULL,       -- 微信 unionid，用于多端归并
  verified_at   BIGINT NOT NULL DEFAULT 0,
  last_used_at  BIGINT NOT NULL DEFAULT 0,
  unbound_at    BIGINT NOT NULL DEFAULT 0,
  created_at    BIGINT NOT NULL DEFAULT 0,
  UNIQUE KEY uk_provider_subject (provider, subject),
  KEY idx_user (user_id),
  KEY idx_union (provider, union_id)
);
```

取舍说明（对抗审查后的结论）：

| 方案 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- |
| A. 继续加列 `phone` | 改动最小，与现有 `wechat_id` 同构 | 换绑丢历史；无法多号；每加一种方式都要动白名单与解绑判定 | 不采用 |
| B. 全量迁移到 identities，旧列废弃 | 模型最干净 | 要改 `FillUserByGitHubId` 等全部登录路径，回归面覆盖整个认证子系统 | 本期不做 |
| C. **新 provider 走 identities，旧列不动** | 零回归；新能力有正确模型；未来加 Apple/QQ 只加行 | 「用户全部登录方式」要聚合两处查询 | **采用** |

C 的代价用一个聚合函数吃掉：`model.ListUserLoginMethods(userID)` 同时读旧列与新表，
只在对外的「账号安全」页面用，登录路径各走各的。

### 5.3 手机号规范化

- 统一存 E.164：`+8613800138000`
- 前端默认 `+86`，允许切换国家码；**不猜**用户输入的是哪个国家
- 展示时中间四位打码：`138****8000`
- 唯一性由 `uk_provider_subject` 保证；未验证的手机号不写入（先验证后落库）

### 5.4 与 AuthVersion 的关系

绑定/解绑手机号属于账号安全变更，必须 `IncrementUserAuthVersionWithTx`，
让其他设备的会话立即失效。现有 `ChangeUserPassword` 已是这个模式，照抄。

---

## 6. 手机验证码登录

### 6.1 流程

**登录（已注册）**

```
输入手机号 → 人机校验(Turnstile) → POST /api/user/mobile/code (scene=login)
  → 服务端三层限流 → 生成 6 位码 → Redis(300s) → 短信网关
  → 用户输入 → POST /api/user/mobile/login {phone, code}
  → 校验并消费验证码 → 查 user_identities(provider=mobile, subject=+86...)
      ├─ 命中 → setupLogin(user)  ← 与密码登录同一出口，2FA 照常
      └─ 未命中 → 返回 need_register=true（不自动建号，见 8.1）
```

**注册**

```
POST /api/user/mobile/code (scene=register) → 同上
POST /api/user/mobile/register {phone, code, username?, password?, aff_code?}
  → 消费验证码 → 事务内：建 user + 建 identity → setupLogin
```

**为什么登录不自动注册**：自动注册会让「输错一位手机号」的人凭空得到一个账号，
也让薅羊毛的成本降到一条短信。返回 `need_register` 后由前端切到注册态，多一步，
但账号质量完全不同。如果运营确实要「一键登录即注册」，用开关 `MobileAutoRegister` 控制，
默认关。

### 6.2 风控（三层，缺一不可）

| 层 | Key | 限制 | 目的 |
| --- | --- | --- | --- |
| 单号冷却 | `sms:cd:<phone>` | 60 秒 | 防连点、防单号轰炸 |
| 单号日限 | `sms:day:<phone>` | 10 条/24h | 防单号被刷 |
| 单 IP 时限 | `sms:ip:<ip>:h` | 20 条/1h | 防肉鸡换号 |
| 单 IP 日限 | `sms:ip:<ip>:d` | 100 条/24h | 同上 |
| 全局熔断 | `sms:global:d` | 5000 条/日 | 被大规模攻击时止血 |
| 人机校验 | Turnstile | 每次发码 | 挡住脚本 |
| 失败锁 | `sms:fail:<phone>` | 5 次 | 防 6 位码爆破 |

- `ClientIP` 必须走项目现有可信代理配置，否则攻击者改 `X-Forwarded-For` 就能绕过。
- 错误码统一：超限返回 429 + `Retry-After`，前端展示「请 58 秒后再试」。
- 验证码只存哈希（`sha256(code + phone + 服务端盐)`），Redis 泄漏也无法直接使用。
- 全天发送量打进监控，日环比涨幅 > 3 倍告警。

### 6.3 短信网关

```
service/sms/
  provider.go   -- Provider 接口：Send(ctx, phone, templateID, params) (msgID, error)
  aliyun.go     -- 阿里云 dysmsapi
  tencent.go    -- 腾讯云 SMS
  mock.go       -- 本地与 CI，固定码且不真发
  limiter.go    -- 上面六条限流
```

选择理由：两家都支持签名 + 模板报备、送达回执、按量计费；接口层抽象一次，
以后换供应商不改调用点。

配置项（走 option 表，后台可改）：

| Key | 说明 |
| --- | --- |
| `MobileLoginEnabled` | 总开关，关则前端不显示手机号 tab |
| `MobileAutoRegister` | 未注册时是否自动建号，默认 false |
| `SmsProvider` | `aliyun` / `tencent` / `mock` |
| `SmsAccessKeyId` / `SmsAccessKeySecret` | **只从环境变量读，不入库** |
| `SmsSignName` | 已报备签名 |
| `SmsTemplateCode` | 验证码模板 |

> 凭据按项目既有约定处理：真实 Key 只出现在服务器 `.env`，任何受版本控制的文件里都是占位。

### 6.4 成本

- 国内验证码短信约 0.04–0.05 元/条（按量阶梯，以供应商当期价为准）
- 按日活 1000、人均 1.2 条估算：约 50 元/日，1500 元/月
- 被刷的典型量级是正常量的 10–100 倍，所以 6.2 的限流直接对应「每月多花 0 还是 5 万」

### 6.5 模板与合规

- 短信签名需企业实名，模板需报备（1–2 个工作日）
- 模板内容固定，禁止拼接用户输入，防短信内容注入
- 手机号属个人信息：注册页需单独勾选隐私政策，且不能默认勾选
- 满足《网络安全法》第 24 条真实身份信息认证的最低要求

---

## 7. 微信登录

### 7.1 四种形态，先选型再开发

| 形态 | 需要什么 | 体验 | 能拿手机号 | 适用 |
| --- | --- | --- | --- | --- |
| **开放平台「网站应用」扫码** | 企业主体 + 300 元/年认证 + 已备案域名（备案主体需一致） | PC 扫码，3 秒 | 否 | **PC 主入口** |
| 公众号网页授权（`snsapi_base`） | 认证服务号（300 元/年） | 微信内静默 | 否 | 移动端 H5 |
| 公众号扫码 + 回复验证码 | 任意公众号 + 自建 wechat-server | 扫码后手输 6 位 | 否 | **现有实现，过渡保留** |
| 小程序 `wx.login` + `getPhoneNumber` | 企业小程序 | 一键，含手机号 | 是（约 0.03 元/次） | 有小程序时最优 |

**结论**：PC 走开放平台扫码；移动端有服务号就走网页授权，没有就沿用现有回码；
小程序另开一路。四者共用同一张 `user_identities` 表，靠 `union_id` 归并成同一个人。

> 关键限制：只有 `openid` 时，同一个人在公众号、小程序、网站应用里是三个不同 id。
> 必须申请开放平台账号并绑定这些应用，才能拿到 `unionid`。**没有 unionid 就不要承诺「多端同一账号」。**

### 7.2 开放平台扫码流程

```
GET /api/oauth/wechat/open?redirect=/console
  → 服务端生成 state（Redis 10 分钟，绑定 redirect 与来源 IP 段）
  → 302 到 open.weixin.qq.com/connect/qrconnect?appid=...&scope=snsapi_login&state=...
用户在微信扫码确认
  → 回调 GET /api/oauth/wechat/open/callback?code=...&state=...
  → 校验并消费 state（一次性）
  → code 换 access_token + openid + unionid
  → 查 user_identities(provider=wechat_open, subject=openid) 或 (union_id)
      ├─ 命中 → setupLogin(user)
      └─ 未命中 → 建号（无手机号）→ setupLogin → 引导绑手机号
```

要点：

- `state` 必须一次性、绑定 redirect，防 CSRF 与开放重定向
- 未绑定手机号的微信账号只给最小权限，充值/开 Key 前强制绑手机（合规 + 防刷）
- 头像是微信 CDN 外链，不落地；昵称做长度与敏感词处理

### 7.3 与现有公众号回码的关系

现有 `controller/wechat.go` 调自建 `wechat-server`（`/api/wechat/user?code=`）走的是
「关注公众号回复验证码」路径，`WeChatAuthEnabled` 默认关。
保留它，但归入「其他方式」，不与开放平台扫码共用一个按钮，否则用户不知道点了会发生什么。

### 7.4 资质与时间（这是最长的关键路径）

| 步骤 | 周期 | 备注 |
| --- | --- | --- |
| 开放平台账号注册 + 开发者资质认证 | 1–3 天 | 300 元/年，企业对公打款 |
| 创建「网站应用」并提交审核 | 1–7 天 | 需备案域名、网站可访问、功能说明 |
| 拿到 AppID/AppSecret 并配置 | 即时 | 回调域需与审核一致 |

审核被拒的常见原因：备案主体与认证主体不一致、网站首页无实质内容、域名未备案。
**建议现在就启动资质，代码可以并行做，等 AppID 到位即可联调。**

---

## 8. 注册、绑定、换绑、合并

### 8.1 合并规则表

| 场景 | 判定 | 行为 |
| --- | --- | --- |
| 手机号已存在，微信首次登录 | unionid 未绑定 | 建新号，引导绑手机；**不自动合并** |
| 微信已绑定，用户又用手机号登录 | 手机号属于另一账号 | 提示「该微信已绑定其他账号」，给出解绑指引 |
| 已登录用户绑手机号 | 手机号未被占用 | 写入 identity，`AuthVersion+1` |
| 已登录用户绑手机号 | 手机号已被占用 | 拒绝，提示联系客服并提供申诉入口 |
| 手机号换绑 | 旧号验证 + 新号验证 | 旧 identity 置 `unbound_at`，新号写入，保留历史 |
| 邮箱相同 | — | **永不合并** |

### 8.2 「最后一个登录方式」保护

现有 `ErrLastLoginMethod` 已实现这个语义。新表接入后，解绑手机号前必须确认
用户还有密码 / Passkey / 其他 OAuth，否则拒绝。判定函数要同时看旧列与新表，
这是本期唯一需要小心修改的共享逻辑。

### 8.3 二次放号

运营商回收手机号后会分配给新用户，新用户可凭短信登录旧账号。缓解：

- 绑定手机号时记录时间；超过 12 个月未登录的账号，敏感操作（改密码、提现、看 Key）强制二次验证
- 提供「不是我」申诉入口，走人工
- 注册时若手机号已有账号但长期未登录，不直接拒绝，走申诉而不是静默接管

---

## 9. 接口契约

全部挂在 `/api/user/mobile/*` 与 `/api/oauth/wechat/open*`，走 `router/api-router.go`。

| 方法 | 路径 | 鉴权 | 说明 |
| --- | --- | --- | --- |
| POST | `/api/user/mobile/code` | 匿名 + Turnstile + CriticalRateLimit | 发码，`scene` = login/register/bind/rebind |
| POST | `/api/user/mobile/login` | 匿名 + CriticalRateLimit | 验证码登录，可能返回 2FA challenge |
| POST | `/api/user/mobile/register` | 匿名 + Turnstile | 注册并登录 |
| POST | `/api/user/mobile/bind` | UserAuth + `account_security:write` | 绑定手机号 |
| POST | `/api/user/mobile/rebind` | UserAuth + `account_security:write` | 换绑，需旧号与新号双验证 |
| GET | `/api/oauth/wechat/open` | 匿名 | 302 到授权页 |
| GET | `/api/oauth/wechat/open/callback` | 匿名 | 回调，成功后写 Cookie 并 302 回控制台 |
| POST | `/api/oauth/wechat/mini` | 匿名 | 小程序 code 换登录 |

响应统一走现有信封 `{success, message, data}`；登录成功响应与 `controller.Login` 完全一致
（`access_token` / `session` / `user`），前端可复用 `handleLoginResult`。

三处必须同步改，漏一处就是线上故障：

1. `controller/user.go` 的 `loginMethodFromContext()`：不加 case，审计里全是 `unknown`
2. `middleware/access_token_routes.go`：新端点若允许 PAT 必须登记 scope；登录类明确不允许
3. `model/account_security.go` 的 `AccountLoginMethods`：不解绑判定会漏掉手机号

---

## 10. 前端与后台落点

### 10.1 前端

```
web/src/features/auth/
  sign-in/components/mobile-code-form.tsx   新增：手机号 + 验证码
  sign-in/components/wechat-qr-panel.tsx    新增：扫码面板（轮询 state）
  hooks/use-sms-countdown.ts                新增：60s 倒计时（本地 + 服务端 cooldown 对齐）
  sign-up/components/mobile-sign-up-form.tsx 新增
web/src/features/apiduo-login/index.tsx     只改壳：tab 容器，表单仍由 features/auth 提供
```

皮肤层不重写表单逻辑（现有注释已说明这个约束），新增 tab 只是把两个表单组件挂进去。
`skins.css` 里补 `.al-tabs` 一组样式，六套皮肤共用变量。

i18n：新文案进 `web/src/i18n/apiduo/*.json`，走 `useMcpCopy()` 之外的普通 `t()`；
断言 `i18n/__tests__/apiduo-locales.test.ts` 必须绿。

### 10.2 后台

在现有「系统设置 → 认证设置」（`features/system-settings/auth/`）加两个 section：

- 手机登录：总开关、自动注册、短信商、签名、模板、限流参数、日限额
- 微信登录：开放平台 AppID/Secret（密文展示）、公众号、小程序、回调地址展示与复制

注意：这是上游分组内的页面扩展，不需要登记到「扩展」组；只有**自建独立页面**才要求
在 `site/section-registry.tsx` 与 `APIDUO_SETTINGS_SECTIONS` 登记。

### 10.3 状态字段

`/api/status` 增加：

```json
{
  "mobile_login": true,
  "mobile_register": true,
  "mobile_auto_register": false,
  "wechat_open_login": true,
  "wechat_open_configured": true,
  "sms_cooldown": 60
}
```

前端只按这些字段渲染入口，未配置就不显示，避免「点了报错」。

---

## 11. 分期

| 期 | 内容 | 出口判据 |
| --- | --- | --- |
| **P0**（半天） | 解耦注册入口与自用模式；恢复两站注册入口 | 两站登录页都出现「注册」 |
| **P1**（3–5 天） | 手机验证码登录/注册 + Redis 限流 + 后台配置 + 审计 | 端到端可登录，限流用例全绿 |
| **P2**（资质到位后 2–3 天） | 开放平台扫码 | 扫码登录成功，unionid 落库 |
| **P3** | 绑定/换绑、公众号 H5、小程序 | 换绑保留历史，老号不可再登录 |

P1 不依赖任何外部审核，可以立刻开工；P2 的关键路径是资质，建议今天就去提交。

---

## 12. 验收判据

功能：

- 已注册手机号：发码 → 登录 → 进入控制台，`last_login_at` 更新
- 未注册手机号：登录返回 `need_register`，前端切注册态，不产生空账号
- 注册：验证码消费后不可重复使用；同一手机号二次注册被拒
- 已有 2FA 的用户，手机号登录后仍被要求二次验证
- 绑定：占用手机号被拒；成功后其他设备会话失效（`AuthVersion` 生效）

安全：

- 同号 60 秒内二次发码返回 429，且不产生短信费用
- 验证码错 5 次后，正确码也不再通过
- 伪造 `X-Forwarded-For` 无法绕过 IP 限流
- 日志、审计、响应体中均无明文验证码
- `state` 重放被拒；开放重定向被拒
- 解绑最后一个登录方式被拒

---

## 13. 对抗审查：这套方案会在哪里坏掉

按「最可能先出事」排序。

1. **短信被刷。** 这是唯一直接烧钱的匿名接口。缓解：Turnstile 前置 + 六条限流 + 全局熔断 + 日环比告警。
   残余风险：分布式慢速攻击（每 IP 每天 2 条）。只能靠全局日限额兜底。
2. **二次放号导致账号被接管。** 这是手机号登录的固有缺陷，无法根治。缓解：长期未登录的敏感操作二次验证 + 申诉通道。
3. **`self_use_mode` 与注册的语义耦合再次咬人。** 本次问题就是它引起的。P0 解耦。
4. **微信 unionid 缺失导致一人多号。** 缓解：强制绑手机号；绑定时若手机号已存在，走「合并」而不是新建。
5. **多实例下验证码不一致。** 只要坚持 Redis、不允许内存兜底，就不会发生。
6. **新端点漏登记导致审计为 `unknown`。** 三处同步改（第 9 节），加一条单测断言 `loginMethodFromContext` 覆盖新路径。
7. **`password_login_enabled` 被误关。** 短信通道故障时，密码是唯一兜底。建议加一条后台校验：
   关闭密码登录前，必须先启用至少一种其他登录方式。
8. **开放平台审核被拒。** 备案主体与认证主体不一致是最常见原因。提交前先核对。
9. **前端把 `+86` 写死。** 有海外用户时会输不进去。默认 +86，但允许切换。

---

## 14. 待决问题

1. 未注册手机号登录，默认「引导注册」还是「自动注册」？本文默认引导，开关可改。
2. 注册是否强制邀请码？如果站内有赠送额度，建议强制，否则薅羊毛成本是一条短信。
3. 微信新用户是否强制绑手机号？本文建议强制，但会给转化率带来一次明显下降。
4. 是否已有微信开放平台账号与已备案域名？这决定 P2 能否本周启动。
5. 短信供应商是否已有账号与签名？没有的话，签名报备要 1–2 天，属于 P1 的关键路径。
