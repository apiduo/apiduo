package middleware

func init() {
	// Public site-context: any caller (including PAT) may read site context.
	accessTokenRouteRules["GET /api/apiduo/site-context"] = accessTokenAnyRule

	// RootAdmin site matrix management: session-only (browser console), PAT gets 403 by rule kind.
	accessTokenRouteRules["GET /api/apiduo/admin/sites"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites"] = accessTokenSessionRule
	accessTokenRouteRules["GET /api/apiduo/admin/sites/:site_key"] = accessTokenSessionRule
	accessTokenRouteRules["PUT /api/apiduo/admin/sites/:site_key/draft"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/preflight"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/publish"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/rollback"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/enabled"] = accessTokenSessionRule
	accessTokenRouteRules["POST /api/apiduo/admin/sites/:site_key/plans"] = accessTokenSessionRule

	// WorkBuddy client manifest uses TokenAuth (sk-coding API keys); rule registered for dashboard coverage audit.
	accessTokenRouteRules["GET /api/apiduo/client-config/workbuddy"] = accessTokenAnyRule
}
