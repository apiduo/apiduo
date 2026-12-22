package middleware

func init() {
	accessTokenRouteRules["GET /api/system-task/log-cleanup/estimate"] = accessTokenScopeRule("ops:read")
}
