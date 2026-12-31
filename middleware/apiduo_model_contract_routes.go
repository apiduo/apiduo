package middleware

func init() {
	accessTokenRouteRules["GET /api/apiduo/model-contracts/templates"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["GET /api/apiduo/model-contracts"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["POST /api/apiduo/model-contracts/preview"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["PUT /api/apiduo/model-contracts/:modelId"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["DELETE /api/apiduo/model-contracts/:modelId"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["GET /api/apiduo/model-authoring/gaps"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["GET /api/apiduo/model-authoring/guide"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["POST /api/models/upsert"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["POST /api/apiduo/model-contracts/migrate-preview"] = accessTokenScopeRule("model:read")
	accessTokenRouteRules["POST /api/apiduo/model-contracts/migrate-apply"] = accessTokenScopeRule("model:write")
	accessTokenRouteRules["GET /api/apiduo/model-catalog"] = accessTokenAnyRule
}
