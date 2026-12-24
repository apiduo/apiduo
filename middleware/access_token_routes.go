/* APIDUO:legacy-unmarked:BEGIN */
package middleware

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
)

type accessTokenRuleKind int

const (
	// accessTokenRuleScope requires the token to carry scope.
	accessTokenRuleScope accessTokenRuleKind = iota + 1
	// accessTokenRuleAny accepts every valid scoped token; the handler applies
	// its own checks.
	accessTokenRuleAny
	// accessTokenRuleSession rejects every access token, legacy ones included.
	accessTokenRuleSession
)

type accessTokenRouteRule struct {
	kind  accessTokenRuleKind
	scope string
}

var (
	accessTokenAnyRule     = accessTokenRouteRule{kind: accessTokenRuleAny}
	accessTokenSessionRule = accessTokenRouteRule{kind: accessTokenRuleSession}
)

func accessTokenScopeRule(scope string) accessTokenRouteRule {
	return accessTokenRouteRule{kind: accessTokenRuleScope, scope: scope}
}

// accessTokenRouteRules declares the token rule of every dashboard route that
// is not guarded by RequirePermission, keyed by method and gin full path.
// Casbin-guarded routes declare themselves through
// DeclareAccessTokenPermissionRoute when they are registered.
var accessTokenRouteRules = map[string]accessTokenRouteRule{
	// router/api-router.go: top level
	// APIDUO:plaza:BEGIN
	// 模型目录与 /api/pricing 同为公开接口：匿名可读，PAT 不额外要求 scope。
	"GET /api/models": accessTokenAnyRule,
	// APIDUO:plaza:END
	"GET /api/status/test":                accessTokenScopeRule("log:read"),
	"GET /api/pricing":                    accessTokenAnyRule,
	"GET /api/perf-metrics/summary":       accessTokenAnyRule,
	"GET /api/perf-metrics":               accessTokenAnyRule,
	"GET /api/rankings":                   accessTokenAnyRule,
	"POST /api/oauth/state":               accessTokenSessionRule,
	"POST /api/oauth/email/bind/start":    accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/email/bind/resend":   accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/email/bind":          accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/wechat/bind":         accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/telegram/bind/start": accessTokenSessionRule,
	"GET /api/oauth/:provider":            accessTokenSessionRule,
	"GET /api/verify/methods":             accessTokenAnyRule,
	"POST /api/verify":                    accessTokenAnyRule,

	// router/api-router.go: /api/user (self)
	"GET /api/user/sessions":                       accessTokenSessionRule,
	"DELETE /api/user/sessions/:sid":               accessTokenSessionRule,
	"POST /api/user/sessions/revoke-others":        accessTokenSessionRule,
	"GET /api/user/self/groups":                    accessTokenScopeRule("profile:read"),
	"GET /api/user/self":                           accessTokenScopeRule("profile:read"),
	"GET /api/user/models":                         accessTokenScopeRule("profile:read"),
	"PUT /api/user/self":                           accessTokenScopeRule("profile:write"),
	"DELETE /api/user/self":                        accessTokenScopeRule("account_security:write"),
	"GET /api/user/access_tokens":                  accessTokenSessionRule,
	"GET /api/user/access_tokens/catalog":          accessTokenSessionRule,
	"GET /api/user/access_tokens/scopes":           accessTokenSessionRule,
	"POST /api/user/access_tokens":                 accessTokenSessionRule,
	"PATCH /api/user/access_tokens/:id":            accessTokenSessionRule,
	"DELETE /api/user/access_tokens/:id":           accessTokenSessionRule,
	"DELETE /api/user/access_tokens/legacy":        accessTokenSessionRule,
	"GET /api/user/passkey":                        accessTokenScopeRule("account_security:read"),
	"POST /api/user/passkey/register/begin":        accessTokenScopeRule("account_security:write"),
	"POST /api/user/passkey/register/finish":       accessTokenScopeRule("account_security:write"),
	"POST /api/user/passkey/verify/begin":          accessTokenAnyRule,
	"POST /api/user/passkey/verify/finish":         accessTokenAnyRule,
	"DELETE /api/user/passkey":                     accessTokenScopeRule("account_security:write"),
	"GET /api/user/aff":                            accessTokenScopeRule("wallet:read"),
	"GET /api/user/topup/info":                     accessTokenScopeRule("wallet:read"),
	"GET /api/user/topup/self":                     accessTokenScopeRule("wallet:read"),
	"POST /api/user/topup":                         accessTokenScopeRule("wallet:write"),
	"POST /api/user/pay":                           accessTokenScopeRule("wallet:write"),
	"POST /api/user/amount":                        accessTokenScopeRule("wallet:read"),
	"POST /api/user/stripe/pay":                    accessTokenScopeRule("wallet:write"),
	"POST /api/user/stripe/amount":                 accessTokenScopeRule("wallet:read"),
	"POST /api/user/creem/pay":                     accessTokenScopeRule("wallet:write"),
	"POST /api/user/waffo/amount":                  accessTokenScopeRule("wallet:read"),
	"POST /api/user/waffo/pay":                     accessTokenScopeRule("wallet:write"),
	"POST /api/user/waffo-pancake/amount":          accessTokenScopeRule("wallet:read"),
	"POST /api/user/waffo-pancake/pay":             accessTokenScopeRule("wallet:write"),
	"POST /api/user/aff_transfer":                  accessTokenScopeRule("wallet:write"),
	"PUT /api/user/setting":                        accessTokenScopeRule("profile:write"),
	"GET /api/user/2fa/status":                     accessTokenScopeRule("account_security:read"),
	"POST /api/user/2fa/setup":                     accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/enable":                    accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/disable":                   accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/backup_codes":              accessTokenScopeRule("account_security:write"),
	"GET /api/user/checkin":                        accessTokenScopeRule("wallet:read"),
	"POST /api/user/checkin":                       accessTokenScopeRule("wallet:write"),
	"GET /api/user/oauth/bindings":                 accessTokenScopeRule("account_security:read"),
	"DELETE /api/user/oauth/bindings/:provider_id": accessTokenScopeRule("account_security:write"),

	// router/api-router.go: /api/user (admin)
	"GET /api/user/":                                   accessTokenScopeRule("user:read"),
	"GET /api/user/topup":                              accessTokenScopeRule("billing:read"),
	"POST /api/user/topup/complete":                    accessTokenScopeRule("billing:write"),
	"GET /api/user/search":                             accessTokenScopeRule("user:read"),
	"GET /api/user/:id/oauth/bindings":                 accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/oauth/bindings/:provider_id": accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id/bindings/:binding_type":      accessTokenScopeRule("user:write"),
	"GET /api/user/:id":                                accessTokenScopeRule("user:read"),
	"POST /api/user/":                                  accessTokenScopeRule("user:write"),
	"POST /api/user/manage":                            accessTokenScopeRule("user:write"),
	"PUT /api/user/":                                   accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id":                             accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id/reset_passkey":               accessTokenScopeRule("user:write"),
	"GET /api/user/2fa/stats":                          accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/2fa":                         accessTokenScopeRule("user:write"),

	// router/api-router.go: /api/subscription
	"GET /api/subscription/plans":                                    accessTokenScopeRule("wallet:read"),
	"GET /api/subscription/self":                                     accessTokenScopeRule("wallet:read"),
	"PUT /api/subscription/self/preference":                          accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/balance/pay":                             accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/epay/pay":                                accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/stripe/pay":                              accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/creem/pay":                               accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/waffo-pancake/pay":                       accessTokenScopeRule("wallet:write"),
	"GET /api/subscription/admin/plans":                              accessTokenScopeRule("billing:read"),
	"POST /api/subscription/admin/plans":                             accessTokenScopeRule("billing:write"),
	"PUT /api/subscription/admin/plans/:id":                          accessTokenScopeRule("billing:write"),
	"PATCH /api/subscription/admin/plans/:id":                        accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/bind":                              accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/plans/:id/subscriptions/reset":     accessTokenScopeRule("billing:write"),
	"GET /api/subscription/admin/users/:id/subscriptions":            accessTokenScopeRule("billing:read"),
	"POST /api/subscription/admin/users/:id/subscriptions":           accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/users/:id/subscriptions/reset":     accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/user_subscriptions/:id/invalidate": accessTokenScopeRule("billing:write"),
	"DELETE /api/subscription/admin/user_subscriptions/:id":          accessTokenScopeRule("billing:write"),

	// router/api-router.go: /api/option
	"GET /api/nav_apps":                                          accessTokenScopeRule("nav_app:read"),
	"GET /api/nav_apps/all":                                      accessTokenScopeRule("nav_app:read"),
	"PUT /api/nav_apps":                                          accessTokenScopeRule("nav_app:write"),
	"GET /api/option/":                                           accessTokenScopeRule("option:read"),
	"GET /api/option/request_policy":                             accessTokenScopeRule("option:read"),
	"PATCH /api/option/request_policy":                           accessTokenScopeRule("option:write"),
	"PUT /api/option/":                                           accessTokenScopeRule("option:write"),
	"PUT /api/option/passkey/domains":                            accessTokenScopeRule("option:write"),
	"GET /api/option/model_pricing":                              accessTokenScopeRule("option:read"),
	"GET /api/option/model_pricing/issues":                       accessTokenScopeRule("option:read"),
	"PATCH /api/option/model_pricing":                            accessTokenScopeRule("option:write"),
	"POST /api/option/model_pricing/convert":                     accessTokenScopeRule("option:read"),
	"POST /api/option/model_pricing/preview":                     accessTokenScopeRule("option:read"),
	"POST /api/option/payment_compliance":                        accessTokenSessionRule,
	"GET /api/option/channel_affinity_cache":                     accessTokenScopeRule("option:read"),
	"DELETE /api/option/channel_affinity_cache":                  accessTokenScopeRule("option:write"),
	"POST /api/option/rest_model_ratio":                          accessTokenScopeRule("option:write"),
	"GET /api/option/waffo-pancake/catalog":                      accessTokenScopeRule("option:read"),
	"POST /api/option/waffo-pancake/pair":                        accessTokenScopeRule("option:write"),
	"POST /api/option/waffo-pancake/save":                        accessTokenScopeRule("option:write"),
	"POST /api/option/waffo-pancake/subscription-product":        accessTokenScopeRule("option:write"),
	"GET /api/option/waffo-pancake/subscription-product-options": accessTokenScopeRule("option:read"),

	// router/api-router.go: /api/custom-oauth-provider, /api/ratio_sync
	"POST /api/custom-oauth-provider/discovery": accessTokenScopeRule("option:write"),
	"GET /api/custom-oauth-provider/":           accessTokenScopeRule("option:read"),
	"GET /api/custom-oauth-provider/:id":        accessTokenScopeRule("option:read"),
	"POST /api/custom-oauth-provider/":          accessTokenScopeRule("option:write"),
	"PUT /api/custom-oauth-provider/:id":        accessTokenScopeRule("option:write"),
	"DELETE /api/custom-oauth-provider/:id":     accessTokenScopeRule("option:write"),
	"GET /api/ratio_sync/channels":              accessTokenScopeRule("option:read"),
	"POST /api/ratio_sync/fetch":                accessTokenScopeRule("option:write"),

	// router/api-router.go: /api/performance, /api/system-task, /api/system-info
	"GET /api/performance/stats":                   accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/disk_cache":           accessTokenScopeRule("ops:write"),
	"POST /api/performance/reset_stats":            accessTokenScopeRule("ops:write"),
	"POST /api/performance/gc":                     accessTokenScopeRule("ops:write"),
	"GET /api/performance/logs":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/logs":                 accessTokenScopeRule("ops:write"),
	"POST /api/system-task/log-cleanup":            accessTokenScopeRule("ops:write"),
	"GET /api/system-task/list":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/system-task/history":              accessTokenScopeRule("ops:write"),
	"GET /api/system-task/current":                 accessTokenScopeRule("ops:read"),
	"GET /api/system-task/:task_id":                accessTokenScopeRule("ops:read"),
	"GET /api/system-info/instances":               accessTokenScopeRule("ops:read"),
	"GET /api/system-info/sync":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/system-info/stale-instances":      accessTokenScopeRule("ops:write"),
	"DELETE /api/system-info/instances/:node_name": accessTokenScopeRule("ops:write"),

	// router/api-router.go: /api/plugin/task
	"GET /api/plugin/task":                           accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task":                          accessTokenScopeRule("plugin:write"),
	"PUT /api/plugin/task":                           accessTokenScopeRule("plugin:write"),
	"GET /api/plugin/task/runtime/status":            accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/marketplace/sources":       accessTokenScopeRule("plugin:read"),
	"PUT /api/plugin/task/marketplace/sources":       accessTokenScopeRule("plugin:write"),
	"GET /api/plugin/task/:key":                      accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/icon":                 accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/versions":             accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task/:key/activate":            accessTokenScopeRule("plugin:write"),
	"POST /api/plugin/task/:key/status":              accessTokenScopeRule("plugin:write"),
	"POST /api/plugin/task/:key/dryrun":              accessTokenScopeRule("plugin:write"),
	"DELETE /api/plugin/task/:key/versions/:version": accessTokenScopeRule("plugin:write"),
	// router/api-router.go: /api/request_plugin
	"PUT /api/request_plugin/instances": accessTokenScopeRule("plugin:write"),
	"POST /api/request_plugin/dry_run":  accessTokenScopeRule("plugin:write"),

	// router/channel-router.go: the key route is RootAuth, not Casbin-guarded.
	"POST /api/channel/:id/key": accessTokenScopeRule(service.AccessTokenScopeOf(authz.ChannelSecretView)),

	// router/authz-router.go
	"GET /api/authz/catalog": accessTokenScopeRule("user:read"),

	// router/api-router.go: /api/token
	"GET /api/token/":            accessTokenScopeRule("api_key:read"),
	"GET /api/token/search":      accessTokenScopeRule("api_key:read"),
	"GET /api/token/auto-groups": accessTokenScopeRule("api_key:read"),
	"GET /api/token/:id":         accessTokenScopeRule("api_key:read"),
	"POST /api/token/:id/key":    accessTokenScopeRule("api_key:reveal"),
	"POST /api/token/":           accessTokenScopeRule("api_key:write"),
	"PUT /api/token/":            accessTokenScopeRule("api_key:write"),
	"DELETE /api/token/:id":      accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch":      accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch/keys": accessTokenScopeRule("api_key:reveal"),

	// router/api-router.go: /api/redemption
	"GET /api/redemption/":           accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/search":     accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/:id":        accessTokenScopeRule("redemption:read"),
	"POST /api/redemption/":          accessTokenScopeRule("redemption:write"),
	"POST /api/redemption/batch":     accessTokenScopeRule("redemption:write"),
	"PUT /api/redemption/":           accessTokenScopeRule("redemption:write"),
	"DELETE /api/redemption/invalid": accessTokenScopeRule("redemption:write"),
	"DELETE /api/redemption/:id":     accessTokenScopeRule("redemption:write"),

	// router/api-router.go: /api/audit, /api/log, /api/data
	"GET /api/audit/self":                       accessTokenScopeRule("usage:read"),
	"GET /api/log/":                             accessTokenScopeRule("log:read"),
	"GET /api/log/stat":                         accessTokenScopeRule("log:read"),
	"GET /api/log/self/stat":                    accessTokenScopeRule("usage:read"),
	"GET /api/log/channel_affinity_usage_cache": accessTokenScopeRule("log:read"),
	"GET /api/log/search":                       accessTokenScopeRule("log:read"),
	"GET /api/log/self":                         accessTokenScopeRule("usage:read"),
	"GET /api/log/self/search":                  accessTokenScopeRule("usage:read"),
	"GET /api/log/export":                       accessTokenScopeRule("log:read"),
	"GET /api/log/self/export":                  accessTokenScopeRule("usage:read"),
	"GET /api/data/":                            accessTokenScopeRule("log:read"),
	"GET /api/data/perf-metrics/summary":        accessTokenScopeRule("log:read"),
	"GET /api/data/users":                       accessTokenScopeRule("log:read"),
	"GET /api/data/self":                        accessTokenScopeRule("usage:read"),
	"GET /api/data/flow":                        accessTokenScopeRule("log:read"),
	"GET /api/data/flow/self":                   accessTokenScopeRule("usage:read"),
	// APIDUO:sk-analytics:BEGIN
	"GET /api/data/sk":      accessTokenScopeRule("log:read"),
	"GET /api/data/sk/self": accessTokenScopeRule("usage:read"),
	// APIDUO:sk-analytics:END
	// APIDUO:trace:BEGIN
	// Trace jump-link config; same reach as the log page itself.
	"GET /api/apiduo/trace/config": accessTokenScopeRule("log:read"),
	// APIDUO:trace:END
	// APIDUO:capacity-forecast:BEGIN
	"GET /api/data/series":        accessTokenScopeRule("log:read"),
	"GET /api/data/series/self":   accessTokenScopeRule("usage:read"),
	"GET /api/data/user-balances": accessTokenScopeRule("log:read"),
	// APIDUO:capacity-forecast:END
	// APIDUO:growth:BEGIN
	// 增长看板走 AdminAuth，没有对应的 Casbin 权限，所以 scope 借 user 资源：
	// 它读的是用户列表与用量派生，写的是用户 tier、运营记录与批处理。
	// 若以后把 growth 提成独立资源，这里应改成 DeclareAccessTokenPermissionRoute。
	"GET /api/growth/overview":                     accessTokenScopeRule("user:read"),
	"GET /api/growth/users":                        accessTokenScopeRule("user:read"),
	"GET /api/growth/users/:id":                    accessTokenScopeRule("user:read"),
	"GET /api/growth/alerts":                       accessTokenScopeRule("user:read"),
	"GET /api/growth/batches":                      accessTokenScopeRule("user:read"),
	"GET /api/growth/models":                       accessTokenScopeRule("user:read"),
	"GET /api/growth/settings":                     accessTokenScopeRule("user:read"),
	"PUT /api/growth/users/:id/tier":               accessTokenScopeRule("user:write"),
	"POST /api/growth/users/:id/touches":           accessTokenScopeRule("user:write"),
	"POST /api/growth/alerts/:userId/:kind/status": accessTokenScopeRule("user:write"),
	"POST /api/growth/batches":                     accessTokenScopeRule("user:write"),
	"POST /api/growth/batches/:id/stop":            accessTokenScopeRule("user:write"),
	"PUT /api/growth/settings":                     accessTokenScopeRule("user:write"),
	"POST /api/growth/recompute":                   accessTokenScopeRule("user:write"),
	// APIDUO:growth:END
	// APIDUO:coding-plan:BEGIN
	// 用户侧读接口与 /api/subscription/plans、/api/subscription/self 同属订阅域，
	// 沿用 wallet:read；配置页读写的是订阅计划上的 Coding 字段与全局开关，
	// 与订阅计划管理同域，复用 billing 资源 scope。
	"GET /api/apiduo/coding-plans/public": accessTokenAnyRule,
	"GET /api/apiduo/coding-plans":        accessTokenScopeRule("wallet:read"),
	"GET /api/apiduo/coding-plan":         accessTokenScopeRule("wallet:read"),
	"GET /api/apiduo/coding-plan/usage":   accessTokenScopeRule("wallet:read"),
	// 令牌管理属于 API Key 凭证域而不是钱包域：只持 wallet:write 的 PAT 只能充值买套餐，
	// 不该能派生（并读到明文）长期 sk-coding-* 调用凭证；与 /api/token/* 的 api_key 规则对齐。
	"GET /api/apiduo/coding-plan/tokens":                     accessTokenScopeRule("api_key:read"),
	"POST /api/apiduo/coding-plan/tokens":                    accessTokenScopeRule("api_key:write"),
	"PATCH /api/apiduo/coding-plan/tokens/:id":               accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/coding-plan/tokens/:id/revoke":         accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/coding-plan/subscriptions/:id/reset":   accessTokenScopeRule("wallet:write"),
	"GET /api/apiduo/admin/coding/readiness":                 accessTokenScopeRule("billing:read"),
	"DELETE /api/apiduo/admin/coding/plans/:id":              accessTokenScopeRule("billing:write"),
	"GET /api/apiduo/admin/coding/plans":                     accessTokenScopeRule("billing:read"),
	"POST /api/apiduo/admin/coding/plans":                    accessTokenScopeRule("billing:write"),
	"PUT /api/apiduo/admin/coding/plans/:id":                 accessTokenScopeRule("billing:write"),
	"PUT /api/apiduo/admin/coding/settings":                  accessTokenScopeRule("billing:write"),
	"POST /api/apiduo/admin/coding/subscriptions/:id/resets": accessTokenScopeRule("billing:write"),
	"POST /api/apiduo/coding-plan/invite/touch":              accessTokenAnyRule,
	"GET /api/apiduo/coding-plan/invite/self":                accessTokenScopeRule("wallet:read"),
	"POST /api/apiduo/coding-plan/invite/bind":               accessTokenSessionRule,
	"POST /api/apiduo/coding-plan/invite/claim":              accessTokenSessionRule,
	"GET /api/apiduo/coding-plan/invite/coupons":             accessTokenScopeRule("wallet:read"),
	"POST /api/apiduo/coding-plan/invite/quote":              accessTokenScopeRule("wallet:read"),
	"GET /api/apiduo/admin/coding/invite/settings":           accessTokenScopeRule("billing:read"),
	"PUT /api/apiduo/admin/coding/invite/settings":           accessTokenScopeRule("billing:write"),
	"GET /api/apiduo/admin/coding/invite/rewards":            accessTokenScopeRule("billing:read"),
	"POST /api/apiduo/admin/coding/invite/rewards/:id/void":  accessTokenScopeRule("billing:write"),

	"PATCH /api/apiduo/admin/coding/subscriptions/:id/concurrency":    accessTokenScopeRule("billing:write"),
	"GET /api/apiduo/admin/coding/subscriptions/:id/ledger/reconcile": accessTokenScopeRule("billing:read"),

	"GET /api/apiduo/coding-plan/subscriptions/:id/usage":        accessTokenScopeRule("usage:read"),
	"GET /api/apiduo/coding-plan/subscriptions/:id/usage/logs":   accessTokenScopeRule("usage:read"),
	"GET /api/apiduo/coding-plan/subscriptions/:id/usage/export": accessTokenSessionRule,
	"GET /api/apiduo/coding-plan/subscriptions/:id/seats":        accessTokenScopeRule("api_key:read"),
	// Key 分组管理（含预算目标、暂停/归档并批量吊销 Key）归入 api_key:write。
	"POST /api/apiduo/coding-plan/subscriptions/:id/seats":                 accessTokenScopeRule("api_key:write"),
	"PATCH /api/apiduo/coding-plan/subscriptions/:id/seats/:seatId":        accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/coding-plan/subscriptions/:id/seats/:seatId/suspend": accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/coding-plan/subscriptions/:id/seats/:seatId/resume":  accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/coding-plan/subscriptions/:id/seats/:seatId/archive": accessTokenScopeRule("api_key:write"),
	"POST /api/apiduo/admin/coding/subscriptions/:id/gate/rebuild":         accessTokenScopeRule("billing:write"),

	"GET /api/apiduo/admin/coding/subscriptions/:id/uncertain-reservations":                     accessTokenScopeRule("billing:read"),
	"POST /api/apiduo/admin/coding/subscriptions/:id/uncertain-reservations/:requestId/resolve": accessTokenScopeRule("billing:write"),
	// APIDUO:coding-plan:END

	// router/api-router.go: /api/group, /api/prefill_group
	"GET /api/group/":               accessTokenScopeRule("group:read"),
	"GET /api/prefill_group/":       accessTokenScopeRule("group:read"),
	"POST /api/prefill_group/":      accessTokenScopeRule("group:write"),
	"PUT /api/prefill_group/":       accessTokenScopeRule("group:write"),
	"DELETE /api/prefill_group/:id": accessTokenScopeRule("group:write"),

	// router/api-router.go: /api/mj, /api/task
	"GET /api/mj/self":                 accessTokenScopeRule("usage:read"),
	"GET /api/mj/":                     accessTokenScopeRule("log:read"),
	"GET /api/task/self":               accessTokenScopeRule("usage:read"),
	"GET /api/task":                    accessTokenScopeRule("log:read"),
	"GET /api/task/:task_id/artifacts": accessTokenScopeRule("usage:read"),

	// router/api-router.go: /api/vendors, /api/models (admin)
	"POST /api/vendors/operations/preview":  accessTokenScopeRule("model:read"),
	"POST /api/vendors/operations":          accessTokenScopeRule("model:write"),
	"GET /api/vendors/":                     accessTokenScopeRule("model:read"),
	"GET /api/vendors/search":               accessTokenScopeRule("model:read"),
	"GET /api/vendors/:id":                  accessTokenScopeRule("model:read"),
	"POST /api/vendors/":                    accessTokenScopeRule("model:write"),
	"PUT /api/vendors/":                     accessTokenScopeRule("model:write"),
	"DELETE /api/vendors/:id":               accessTokenScopeRule("model:write"),
	"GET /api/models/sync_upstream/preview": accessTokenScopeRule("model:read"),
	"POST /api/models/sync_upstream":        accessTokenScopeRule("model:write"),
	"POST /api/models/delete":               accessTokenScopeRule("model:write"),
	"GET /api/models/missing":               accessTokenScopeRule("model:read"),
	"GET /api/models/square_usage":          accessTokenScopeRule("log:read"),
	"POST /api/models/backfill":             accessTokenScopeRule("model:write"),
	// 月度账单：查询出账状态与手动补跑。0.0.225 加接口时漏了这两条声明，
	// 路由覆盖测试因此常红（与本次模型目录改动无关，顺带补齐）。
	"GET /api/billing/issue":  accessTokenScopeRule("billing:read"),
	"POST /api/billing/issue": accessTokenScopeRule("billing:write"),
	"GET /api/models/":        accessTokenScopeRule("model:read"),
	// 广场「按热度」的聚合端点（扫日志表），只读。
	"GET /api/models-usage":  accessTokenScopeRule("model:read"),
	"GET /api/models/search": accessTokenScopeRule("model:read"),
	"GET /api/models/:id":    accessTokenScopeRule("model:read"),
	"POST /api/models/":      accessTokenScopeRule("model:write"),
	"PUT /api/models/":       accessTokenScopeRule("model:write"),
	"DELETE /api/models/:id": accessTokenScopeRule("model:write"),
	// agent 管理面：局部更新、批量打标、字段表
	"PATCH /api/models/:id":  accessTokenScopeRule("model:write"),
	"POST /api/models/batch": accessTokenScopeRule("model:write"),
	"GET /api/models/schema": accessTokenScopeRule("model:read"),
	// 广场场景片：读走 model:read，写走 model:write（与模型目录同一权限面）
	// APIDUO:plaza-scenes-replace-scope:BEGIN
	"PUT /api/models/scenes": accessTokenScopeRule("model:write"),
	// APIDUO:plaza-scenes-replace-scope:END
	"GET /api/models/scenes":        accessTokenScopeRule("model:read"),
	"GET /api/models/scenes/schema": accessTokenScopeRule("model:read"),
	"POST /api/models/scenes":       accessTokenScopeRule("model:write"),
	"POST /api/models/scenes/batch": accessTokenScopeRule("model:write"),
	"PUT /api/models/scenes/order":  accessTokenScopeRule("model:write"),
	"PATCH /api/models/scenes/:id":  accessTokenScopeRule("model:write"),
	"DELETE /api/models/scenes/:id": accessTokenScopeRule("model:write"),

	// router/api-router.go: /api/deployments
	"GET /api/deployments/settings":                     accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/settings/test-connection":    accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/":                             accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/search":                       accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/test-connection":             accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/hardware-types":               accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/locations":                    accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/available-replicas":           accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/price-estimation":            accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/check-name":                   accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/":                            accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/:id":                          accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/logs":                     accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/containers":               accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/containers/:container_id": accessTokenScopeRule("deployment:read"),
	"PUT /api/deployments/:id":                          accessTokenScopeRule("deployment:write"),
	"PUT /api/deployments/:id/name":                     accessTokenScopeRule("deployment:write"),
	"POST /api/deployments/:id/extend":                  accessTokenScopeRule("deployment:write"),
	"DELETE /api/deployments/:id":                       accessTokenScopeRule("deployment:write"),

	// router/relay-router.go
	"POST /pg/chat/completions": accessTokenSessionRule,
	// APIDUO:playground:BEGIN
	// The playground's image and video panels call these the same way the chat
	// panel calls /pg/chat/completions: from the browser, with the session
	// cookie. A relay key must not be able to drive them.
	"POST /pg/images/generations":        accessTokenSessionRule,
	"POST /pg/images/edits":              accessTokenSessionRule,
	"POST /pg/video/generations":         accessTokenSessionRule,
	"GET /pg/video/generations/:task_id": accessTokenSessionRule,
	// APIDUO:playground:END
	// APIDUO:option-batch:BEGIN
	"PUT /api/option/batch": accessTokenScopeRule("option:write"),
	// APIDUO:option-batch:END
	// APIDUO:audit-token-options:BEGIN
	// 审计页筛选下拉。一条路由同时服务管理员（audit:read）与普通用户
	// （usage:read），handler 按 role 收窄范围；规则只能写一个 scope，
	// 取低的那一个，否则普通用户拿自己的 PAT 打开 /audit/self 会 403。
	"GET /api/audit/token-options": accessTokenScopeRule("usage:read"),
	// APIDUO:audit-token-options:END

	// APIDUO:agent-key:BEGIN Registering and revoking a key is a session action,
	// so a token — scoped or legacy — must not be able to perform it.
	"GET /api/agent/keys":        accessTokenSessionRule,
	"POST /api/agent/keys":       accessTokenSessionRule,
	"DELETE /api/agent/keys/:id": accessTokenSessionRule,
	// APIDUO:agent-key:END
	// APIDUO:billing-statement:BEGIN
	// 账单只读。能不能看别人的账由角色 + 目标用户决定，scope 只回答「这个令牌
	// 能不能读账单」；沿用 billing:read 而不是新造 scope，因为它与充值、套餐
	// 账单是同一类权限，运维不必记第二套名字。
	"GET /api/billing/statements":       accessTokenScopeRule("billing:read"),
	"GET /api/billing/statement":        accessTokenScopeRule("billing:read"),
	"GET /api/billing/statement/lines":  accessTokenScopeRule("billing:read"),
	"GET /api/billing/statement/export": accessTokenScopeRule("billing:read"),
	// APIDUO:billing-statement:END
	// APIDUO:official-payment:BEGIN
	"GET /api/user/pay/order/:trade_no":         accessTokenScopeRule("wallet:read"),
	"GET /api/subscription/pay/order/:trade_no": accessTokenScopeRule("wallet:read"),
	// 官方支付回调与浏览器回跳是匿名入口（网关回调、页面跳转），不接受 PAT；
	// 声明为 session 规则后携带 PAT 的调用一律 403，不进入结算逻辑。
	"GET /api/user/alipay/notify":          accessTokenSessionRule,
	"POST /api/user/alipay/notify":         accessTokenSessionRule,
	"GET /api/user/alipay/return":          accessTokenSessionRule,
	"POST /api/user/alipay/return":         accessTokenSessionRule,
	"POST /api/user/wechat/notify":         accessTokenSessionRule,
	"GET /api/subscription/alipay/notify":  accessTokenSessionRule,
	"POST /api/subscription/alipay/notify": accessTokenSessionRule,
	"GET /api/subscription/alipay/return":  accessTokenSessionRule,
	"POST /api/subscription/alipay/return": accessTokenSessionRule,
	"POST /api/subscription/wechat/notify": accessTokenSessionRule,
	// APIDUO:official-payment:END
}

var (
	permissionRouteRulesMu sync.RWMutex
	permissionRouteRules   = map[string]accessTokenRouteRule{}
)

// DeclareAccessTokenPermissionRoute records that the Casbin permission guarding
// a route is also the token scope it requires. It runs while routes are
// registered and panics on conflicting declarations.
func DeclareAccessTokenPermissionRoute(method, fullPath string, permission authz.Permission) {
	key := method + " " + fullPath
	rule := accessTokenScopeRule(service.AccessTokenScopeOf(permission))
	if _, ok := accessTokenRouteRules[key]; ok {
		panic(fmt.Sprintf("access token route %s is declared twice", key))
	}
	permissionRouteRulesMu.Lock()
	defer permissionRouteRulesMu.Unlock()
	if existing, ok := permissionRouteRules[key]; ok && existing != rule {
		panic(fmt.Sprintf("access token route %s is declared with %s and %s", key, existing.scope, rule.scope))
	}
	permissionRouteRules[key] = rule
}

// AccessTokenRouteRule returns the rule for "METHOD /full/path".
func AccessTokenRouteRule(key string) (accessTokenRouteRule, bool) {
	if rule, ok := accessTokenRouteRules[key]; ok {
		return rule, true
	}
	permissionRouteRulesMu.RLock()
	defer permissionRouteRulesMu.RUnlock()
	rule, ok := permissionRouteRules[key]
	return rule, ok
}

// AccessTokenRouteRuleKeys lists every declared route key, sorted.
func AccessTokenRouteRuleKeys() []string {
	permissionRouteRulesMu.RLock()
	keys := slices.Collect(maps.Keys(permissionRouteRules))
	permissionRouteRulesMu.RUnlock()
	keys = slices.AppendSeq(keys, maps.Keys(accessTokenRouteRules))
	slices.Sort(keys)
	return keys
}

// Scope returns the token scope the rule requires, or "" for any/session rules.
func (rule accessTokenRouteRule) Scope() string {
	return rule.scope
}

// Kind names the rule category: "scope", "any" or "session".
func (rule accessTokenRouteRule) Kind() string {
	switch rule.kind {
	case accessTokenRuleScope:
		return "scope"
	case accessTokenRuleAny:
		return "any"
	case accessTokenRuleSession:
		return "session"
	}
	return ""
}
/* APIDUO:legacy-unmarked:END */
