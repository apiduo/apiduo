package middleware

func init() {
	// Public site-context: any caller (including PAT) may read site context.
	accessTokenRouteRules["GET /api/apiduo/site-context"] = accessTokenAnyRule

	// Agent-first management endpoints: RootAdmin session OR PAT with site:read / site:write (minRole=RootUser).
	accessTokenRouteRules["GET /api/apiduo/admin/site-matrix/guide"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["GET /api/apiduo/admin/site-matrix/schema"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["GET /api/apiduo/admin/site-matrix/health"] = accessTokenScopeRule("site:read")

	accessTokenRouteRules["GET /api/apiduo/admin/sites"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["GET /api/apiduo/admin/sites/:site_key"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/preflight"] = accessTokenScopeRule("site:read")

	accessTokenRouteRules["POST /api/apiduo/admin/sites"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["PUT /api/apiduo/admin/sites/:site_key/draft"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/publish"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/rollback"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/enabled"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/plans"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["GET /api/apiduo/admin/sites/:site_key/notify-config"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["PUT /api/apiduo/admin/sites/:site_key/notify-config"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/notify-config/test-sms"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["GET /api/apiduo/coding-plan/remind-pref"] = accessTokenScopeRule("wallet:read")
	accessTokenRouteRules["PUT /api/apiduo/coding-plan/remind-pref"] = accessTokenScopeRule("wallet:write")

	accessTokenRouteRules["GET /api/apiduo/coding-plan/pool-balances"] = accessTokenScopeRule("wallet:read")
	accessTokenRouteRules["POST /api/apiduo/admin/site-pools/remind"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["GET /api/apiduo/admin/site-pools/remind/preview"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["GET /api/apiduo/admin/site-pools/:id/summary"] = accessTokenScopeRule("site:read")
	accessTokenRouteRules["POST /api/apiduo/admin/site-pools/:id/adjust"] = accessTokenScopeRule("site:write")
	accessTokenRouteRules["GET /api/apiduo/admin/site-pools/:id/adjustments"] = accessTokenScopeRule("site:read")

	// WorkBuddy client manifest uses TokenAuth (sk-coding API keys); rule registered for dashboard coverage audit.
	accessTokenRouteRules["GET /api/apiduo/client-config/workbuddy"] = accessTokenAnyRule
}
