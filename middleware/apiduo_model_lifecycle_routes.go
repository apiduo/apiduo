package middleware

func init() {
	const base = "/api/apiduo/admin/model-lifecycle"
	accessTokenRouteRules["GET "+base+"/models"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["POST "+base+"/actions"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["POST "+base+"/scan"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["GET "+base+"/promotions"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["POST "+base+"/promotions"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["PUT "+base+"/promotions/:id"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["DELETE "+base+"/promotions/:id"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["GET "+base+"/settings"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["PUT "+base+"/settings"] = accessTokenScopeRule("model:write")
}
