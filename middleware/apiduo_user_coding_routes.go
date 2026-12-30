package middleware

func init() {
	accessTokenRouteRules["GET /api/user/admin-coding"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["GET /api/user/admin-coding/:id"] = accessTokenScopeRule("user:read")
}
