package middleware

func init() {
	accessTokenRouteRules["GET /api/user/domains"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["GET /api/user/domains/list"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["GET /api/user/domains/:domain/user/:uid"] = accessTokenScopeRule("user:read")
	// 写动作要求 PAT 具备 user:write；若 Provider 额外声明 RequireScope（如 billing:write），控制器还会二次强制校验。
	accessTokenRouteRules["POST /api/user/domains/:domain/user/:uid/actions/:action"] = accessTokenScopeRule("user:write")
}
