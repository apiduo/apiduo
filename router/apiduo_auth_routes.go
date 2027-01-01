package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// registerApiduoAuthRoutes registers Passport P1 phone/WeChat authentication endpoints.
// All routes are registered unconditionally (required by TestAccessTokenRouteRulesCoverEveryDashboardRoute);
// runtime toggles are enforced inside handlers.
func registerApiduoAuthRoutes(g *gin.RouterGroup) {
	r := g.Group("/apiduo/auth", middleware.DisableCache())
	// Branded endpoints:
	r.GET("/site-config", middleware.ApiduoAuthIPRateLimit(120, 60, "ACFG"), controller.ApiduoAuthSiteConfig)
	r.GET("/pow-challenge", middleware.ApiduoAuthIPRateLimit(30, 60, "APOW"), controller.ApiduoAuthPowChallenge)
	r.GET("/me", middleware.UserAuth(), controller.ApiduoAuthMe)

	// Anonymous phone login:
	r.POST("/sms/send", middleware.ApiduoAuthIPRateLimit(30, 600, "ASMS"), controller.ApiduoAuthSMSSend)
	r.POST("/sms/verify", middleware.ApiduoAuthIPRateLimit(60, 600, "ASVS"), controller.ApiduoAuthSMSVerify)

	// Session-scoped SMS send (bind / phone_rebind):
	r.POST("/phone/sms/send", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(15, 600, "APSM"), controller.ApiduoAuthPhoneSMSSend)

	// WeChat pending phone verification send & device verification send:
	r.POST("/wechat/pending/sms/send", middleware.ApiduoAuthIPRateLimit(20, 600, "AWPS"), controller.ApiduoAuthWechatPendingSMSSend)
	r.POST("/device/sms/send", middleware.ApiduoAuthIPRateLimit(20, 600, "ADSM"), controller.ApiduoAuthDeviceSMSSend)
	r.POST("/device/verify", middleware.ApiduoAuthIPRateLimit(40, 600, "ADVR"), controller.ApiduoAuthDeviceVerify)

	// WeChat OAuth flow:
	r.POST("/wechat/start", middleware.ApiduoAuthIPRateLimit(60, 600, "AWXS"), controller.ApiduoAuthWechatStart)
	r.GET("/wechat/callback", middleware.ApiduoAuthIPRateLimit(120, 60, "AWCB"), controller.ApiduoAuthWechatCallback)
	r.GET("/wechat/sandbox-qr", middleware.ApiduoAuthIPRateLimit(60, 60, "AWSQ"), controller.ApiduoAuthWechatSandboxQR)
	// WeChat Central OAuth Proxy (hub + satellite endpoints; origin allowlist enforced inside handlers)
	r.GET("/wechat/proxy/status", middleware.ApiduoAuthIPRateLimit(120, 60, "AWPS"), controller.ApiduoWechatProxyStatus)
	r.GET("/wechat/proxy/authorize", middleware.ApiduoAuthIPRateLimit(60, 600, "AWPA"), controller.ApiduoWechatProxyAuthorize)
	r.GET("/wechat/proxy/callback", middleware.ApiduoAuthIPRateLimit(120, 600, "AWPC"), controller.ApiduoWechatProxyCallback)
	r.POST("/wechat/proxy/exchange", middleware.ApiduoAuthIPRateLimit(120, 600, "AWPE"), controller.ApiduoWechatProxyExchange)
	r.GET("/wechat/proxy/land", middleware.ApiduoAuthIPRateLimit(120, 600, "AWPL"), controller.ApiduoWechatProxyLand)
	r.GET("/wechat/redeem", middleware.ApiduoAuthIPRateLimit(60, 600, "AWRD"), controller.ApiduoAuthWechatRedeem)
	r.POST("/wechat/handoff", middleware.ApiduoAuthIPRateLimit(60, 600, "AWHO"), controller.ApiduoAuthWechatHandoff)
	r.POST("/wechat/complete-bind-phone", middleware.ApiduoAuthIPRateLimit(40, 600, "AWVB"), controller.ApiduoAuthWechatCompleteBindPhone)

	// Pending-bind management (session required, PAT rejected):
	r.GET("/wechat/pending-bind", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(30, 600, "AWGB"), controller.ApiduoAuthWechatPendingBind)
	r.POST("/wechat/pending-cancel", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(30, 600, "AWPC"), controller.ApiduoAuthWechatPendingCancel)
	r.POST("/wechat/bind/start", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "AWBS"), controller.ApiduoAuthWechatBindStart)
	r.GET("/wechat/bind/redeem", middleware.ApiduoAuthIPRateLimit(60, 600, "AWBR"), controller.ApiduoAuthWechatBindRedeem)
	r.POST("/wechat/bind/confirm", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "AWBC"), controller.ApiduoAuthWechatBindConfirm)
	r.POST("/wechat/unbind", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "AWUB"), controller.ApiduoAuthWechatUnbind)

	// Step-up (session required, PAT rejected):
	r.POST("/step-up/sms/send", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(10, 600, "ASUS"), controller.ApiduoAuthStepUpSMSSend)
	r.POST("/step-up/verify", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "ASUV"), controller.ApiduoAuthStepUpVerify)
	r.POST("/step-up/passkey-prepare", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "ASPP"), controller.ApiduoAuthPasskeyPrepare)
	r.POST("/step-up/exchange-proof", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(20, 600, "ASEP"), controller.ApiduoAuthExchangeProof)

	// Phone binding lifecycle (session required, PAT rejected):
	r.POST("/phone/bind", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(15, 600, "APBD"), controller.ApiduoAuthPhoneBind)
	r.POST("/phone/rebind", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(15, 600, "APRB"), controller.ApiduoAuthPhoneRebind)
	r.POST("/phone/unbind", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(15, 600, "APUB"), controller.ApiduoAuthPhoneUnbind)
	r.POST("/password/set-initial", middleware.UserAuth(), middleware.ApiduoAuthUserRateLimit(15, 600, "APSI"), controller.ApiduoAuthPasswordSetInitial)

	// Admin configuration (Root browser session only):
	admin := r.Group("/admin", middleware.RootAuth())
	admin.GET("/config", middleware.ApiduoAuthUserRateLimit(60, 600, "AAGC"), controller.ApiduoAdminAuthConfigGet)
	admin.PUT("/config", middleware.ApiduoAuthUserRateLimit(30, 600, "AAUC"), controller.ApiduoAdminAuthConfigUpdate)
	admin.GET("/credentials", middleware.ApiduoAuthUserRateLimit(60, 600, "AACG"), controller.ApiduoAdminGetCredentials)
	admin.PUT("/credentials", middleware.ApiduoAuthUserRateLimit(30, 600, "AACU"), controller.ApiduoAdminUpdateCredentials)
	admin.POST("/sms/test/prepare", middleware.ApiduoAuthUserRateLimit(30, 600, "AASP"), controller.ApiduoAdminPrepareTestSMS)
	admin.POST("/sms/test", middleware.ApiduoAuthUserRateLimit(10, 600, "AAST"), controller.ApiduoAdminTestSMS)
	admin.DELETE("/identities/:id", middleware.ApiduoAuthUserRateLimit(30, 600, "AADI"), controller.ApiduoAdminAuthIdentityDelete)
	admin.GET("/users/:id/identities", middleware.ApiduoAuthUserRateLimit(60, 600, "AUGI"), controller.ApiduoAdminListUserIdentities)
	admin.POST("/users/:id/phone/prepare", middleware.ApiduoAuthUserRateLimit(60, 600, "AUPP"), controller.ApiduoAdminPreparePhoneRebind)
	admin.PUT("/users/:id/phone", middleware.ApiduoAuthUserRateLimit(30, 600, "AUUR"), controller.ApiduoAdminUserMobileRebind)
	admin.GET("/identities/:id/prepare-unbind", middleware.ApiduoAuthUserRateLimit(60, 600, "AUPI"), controller.ApiduoAdminPrepareIdentityUnbind)
	admin.POST("/users/by-phone", middleware.ApiduoAuthUserRateLimit(30, 600, "AUPB"), controller.ApiduoAdminLookupUserByMobile)
	registerApiduoAgentSMSConfigRoutes(g)
}

// registerApiduoAgentSMSConfigRoutes exposes scoped-PAT operable SMS channel management under /api/apiduo/*.
// Called from existing APIDUO route registration path via init-free explicit hook below.
func registerApiduoAgentSMSConfigRoutes(g *gin.RouterGroup) {
	agentAdmin := g.Group("/apiduo/admin/auth/sms-config", middleware.AdminAuth(), middleware.DisableCache())
	agentAdmin.GET("/guide", middleware.ApiduoAuthUserRateLimit(120, 60, "ASSG"), controller.ApiduoAgentGetSMSConfigGuide)
	agentAdmin.GET("/schema", middleware.ApiduoAuthUserRateLimit(120, 60, "ASSC"), controller.ApiduoAgentGetSMSConfigSchema)
	agentAdmin.GET("", middleware.ApiduoAuthUserRateLimit(120, 60, "ASSR"), controller.ApiduoAgentGetSMSConfig)
	agentAdmin.POST("/preview", middleware.ApiduoAuthUserRateLimit(60, 60, "ASSP"), controller.ApiduoAgentPreviewSMSConfig)
	agentAdmin.PUT("", middleware.ApiduoAuthUserRateLimit(30, 60, "ASSU"), controller.ApiduoAgentUpdateSMSConfig)
}
