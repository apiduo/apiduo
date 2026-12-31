package middleware

// SMS provider/channel configuration management endpoints for AI Agents and admin automation.
// Scope domain user:read / user:write matches login-identity and user security management;
// routes are ALSO guarded by middleware.AdminAuth() (user role >= AdminUser) so ordinary
// users' PATs cannot access them even if granted user:* scopes.
func init() {
	accessTokenRouteRules["GET /api/apiduo/admin/auth/sms-config/guide"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["GET /api/apiduo/admin/auth/sms-config/schema"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["GET /api/apiduo/admin/auth/sms-config"] = accessTokenScopeRule("user:read")
	accessTokenRouteRules["POST /api/apiduo/admin/auth/sms-config/preview"] = accessTokenScopeRule("user:write")
	accessTokenRouteRules["PUT /api/apiduo/admin/auth/sms-config"] = accessTokenScopeRule("user:write")
}
