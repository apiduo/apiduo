package middleware

// 联系与客服配置的 PAT scope 声明（APIDUO:contact-support:routes）。
//
// 自有 init() 追加规则，不动上游 access_token_routes.go 的字面量：
//   - contact:read：读管理端草稿/已发布/版本历史/健康检查/schema/沙盒预览（preview 不落库）。
//   - contact:write：写草稿、发布、回滚与处理商务需求收件箱。
//     （发布与回滚同样要求 contact:write 且 PAT 所属用户必须是 Root，由 RootAuth 统一强制。）
func init() {
	// 管理端配置与元数据（读）
	for _, path := range []string{
		"/api/apiduo/admin/contact-setting",
		"/api/apiduo/admin/contact-setting/health",
		"/api/apiduo/admin/contact-setting/guide",
		"/api/apiduo/admin/contact-setting/releases",
		"/api/apiduo/admin/contact-setting/releases/:revision",
	} {
		accessTokenRouteRules["GET "+path] = accessTokenScopeRule("contact:read")
	}
	// 预览只返回净化后的公开结构、不落库，归读权限
	accessTokenRouteRules["POST /api/apiduo/admin/contact-setting/preview"] = accessTokenScopeRule("contact:read")

	// 写草稿 / 发布 / 回滚
	accessTokenRouteRules["PUT /api/apiduo/admin/contact-setting/draft"] = accessTokenScopeRule("contact:write")
	accessTokenRouteRules["POST /api/apiduo/admin/contact-setting/publish"] = accessTokenScopeRule("contact:write")
	accessTokenRouteRules["POST /api/apiduo/admin/contact-setting/rollback"] = accessTokenScopeRule("contact:write")

	// 商务需求收件箱：含客户联系方式（PII），读取也要求 Root 身份 + contact:read scope，写入要求 contact:write
	accessTokenRouteRules["GET /api/apiduo/admin/contact-inquiries"] = accessTokenScopeRule("contact:read")
	accessTokenRouteRules["PATCH /api/apiduo/admin/contact-inquiries/:id"] = accessTokenScopeRule("contact:write")
}
