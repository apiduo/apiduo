package middleware

func init() {
	// 管理员代客消耗窗口重置卡（单数 reset）与发卡（复数 resets）都属 billing:write，
	// 放在自有文件声明，避免上游 middleware/access_token_routes.go 增加标记块。
	accessTokenRouteRules["POST /api/apiduo/admin/coding/subscriptions/:id/reset"] = accessTokenScopeRule("billing:write")
	// 用户详情抽屉专用的开通/作废入口（与上游通用订阅管理一致要求 billing:write）
	accessTokenRouteRules["POST /api/apiduo/admin/coding/users/:id/subscriptions"] = accessTokenScopeRule("billing:write")
	accessTokenRouteRules["POST /api/apiduo/admin/coding/subscriptions/:id/cancel"] = accessTokenScopeRule("billing:write")
}
