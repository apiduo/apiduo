package router

// 自有路由的注册表。
//
// `api-router.go` 是上游文件，每插一个标记块就多一处未来要解冲突的位置。
// 这里把「加一组新接口」的成本从「往上游文件里插一块」降到「往切片里加一行」：
// `api-router.go` 里只剩一个固定挂接点，与功能数量无关。
//
// 存量的三块（`/option` 批量、`/discount`、审计令牌选项）没有搬进来 —— 它们挂在
// 深层 group 内，依赖父 group 的中间件，搬出来等于手工重建一遍继承链，风险大于收益。
// 那三块留在原处，但不再是增量模式。
//
// 新功能一律往 `apiduoModules` 里加，不要在 `api-router.go` 里新开块。

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// apiduoModule 是一组自有关路由。
type apiduoModule struct {
	// name 与标记块里的 feature 名一致，只用于阅读与排错，不参与路由。
	name     string
	register func(*gin.RouterGroup)
}

// apiduoModules 的顺序就是注册顺序。
//
// 用显式切片而不是 init() 注册：init 的执行顺序由 import 顺序决定，等于把
// 「谁先注册」交给编译器；而这个顺序要能在代码里一眼读到。
var apiduoModules = []apiduoModule{
	{"agent-key", registerApiduoAgentKeys},
	{"announcement", registerApiduoAnnouncement},
	{"appearance", registerApiduoAppearance},
	{"dynamic-nav", registerApiduoDynamicNav},
	{"sk-analytics", registerApiduoSkAnalytics},
	{"capacity-forecast", registerApiduoCapacityForecast},
	{"growth", registerApiduoGrowth},
	{"ops", registerApiduoOps},
	{"trace", registerApiduoTrace},
	{"export-file", registerApiduoExportFile},
	// 账单：这个文件本身是 apiduo 自有文件，不需要额外的合并标记。
	{"billing-statement", registerApiduoBillingStatement},
	{"model-catalog", registerApiduoModelCatalog},
	{"model-lifecycle", registerApiduoModelLifecycle},
	{"model-contract", registerApiduoModelContract},
	{"model-authoring", registerApiduoModelAuthoring},
	{"coding-plan", registerApiduoCodingPlan},
	{"auth", registerApiduoAuthRoutes},
	{"model-catalog-public", registerPublicModelCatalog},
	{"contact-support", registerApiduoContact},
	{"site-matrix", registerApiduoSiteMatrix},
}

// registerApiduoRoutes 是 `api-router.go` 里的唯一挂接点。
//
// 必须在 apiRouter 的 Use(...) 之后调用：gzip、访问令牌审计、请求体清理、
// 全局限流四个中间件要先挂上，否则这里注册的路由会绕过它们。
func registerApiduoRoutes(g *gin.RouterGroup) {
	// Protect merged site credit pools from accidental whole-pool invalidate/delete on upstream routes
	// registered AFTER this call (subscriptionAdminRoute group is declared later in api-router.go).
	g.Use(SitePoolAdminWriteGuard())
	// Per-host policy: forbid username+password registration on designated hosts (e.g. jieapi.cn).
	// Must be registered before upstream userRoute.POST("/register") so its middleware runs first.
	g.Use(PhoneOnlyRegisterHostGuard())

	// APIDUO:user-coding-admin:BEGIN
	// 用户管理的业务域视图：静态子路径 /admin-coding 与 /domains 优先于 /api/user/:id，不与现有路由冲突。
	userCodingAdmin := g.Group("/user/admin-coding", middleware.DisableCache(), middleware.AdminAuth())
	userCodingAdmin.GET("", controller.AdminListUsersWithCoding)
	userCodingAdmin.GET("/:id", controller.AdminGetUserCodingDetail)
	userDomainsAdmin := g.Group("/user/domains", middleware.DisableCache(), middleware.AdminAuth())
	userDomainsAdmin.GET("", controller.AdminUserDomainDirectory)
	userDomainsAdmin.GET("/list", controller.AdminListUsersWithDomains)
	userDomainsAdmin.GET("/:domain/user/:uid", controller.AdminGetUserDomainDetail)
	userDomainsAdmin.POST("/:domain/user/:uid/actions/:action", controller.AdminExecuteUserDomainAction)
	// APIDUO:user-coding-admin:END

	for _, module := range apiduoModules {
		module.register(g)
	}
}

// 导出文件下载：账单、报表这类产物落在 data/exports 下，靠签名或管理员会话取走。
//
// 用 TryUserAuth 而不是 UserAuth：带签名的链接是发给客户的，他们可能没登录，
// 甚至没有账号；有会话时才有 role 可判管理员。
func registerApiduoExportFile(g *gin.RouterGroup) {
	exportRoute := g.Group("/export")
	exportRoute.Use(middleware.DisableCache())
	{
		exportRoute.GET("/files/*key", middleware.TryUserAuth(), controller.DownloadExportFile)
	}
}

func registerApiduoAgentKeys(g *gin.RouterGroup) {
	// Anonymous by design: these only mint a random nonce and verify a
	// signature, so there is nothing to protect with a token. Both are
	// rate-limited because they are reachable without credentials.
	//
	// 请求体上限每次请求现读配置（middleware 内部如此），所以这里再取一次
	// 与 api-router.go 里那个变量语义相同，不是快照。
	bodyLimit := middleware.AnonymousRequestBodyLimit()
	agentRoute := g.Group("/agent")
	{
		agentRoute.POST("/challenge", middleware.CriticalRateLimit(), middleware.DisableCache(), bodyLimit, controller.RequestAgentChallenge)
		agentRoute.POST("/exchange", middleware.CriticalRateLimit(), middleware.DisableCache(), bodyLimit, controller.ExchangeAgentSignature)

		// Managing keys is a browser action, so the same prefix carries a
		// session guard. Keeping it here rather than under /api/user means the
		// whole feature lives behind one path an operator can remember.
		agentKeyRoute := agentRoute.Group("/keys")
		agentKeyRoute.Use(middleware.DisableCache(), middleware.UserAuth())
		{
			agentKeyRoute.GET("", controller.ListAgentKeys)
			agentKeyRoute.POST("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.CreateAgentKey)
			agentKeyRoute.DELETE("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.RevokeAgentKey)
		}
	}
}

// 公告管理：根级运营动作，与 /api/option 同一风险等级，因此仍用 RootAuth。
// 单独开资源而不是复用 option:write —— agent key 会长期持有这个 scope，
// 给它 option:write 等于把 OAuth 密钥和支付配置一起交出去。
func registerApiduoAnnouncement(g *gin.RouterGroup) {
	// 公告只给已登录读者看：未登录的人连站点名都不一定知道，不该先收到
	// 维护窗口和计费变更。这条边界是产品决定，不是权限细节。
	// RSS：匿名订阅源，只输出功能更新（changelog）—— 运营公告不进公网。
	g.GET("/announcements/rss", controller.ListAnnouncementRSS)
	// TV 大屏：screen_key 授权，免登录。物理屏没法输密码，只能靠链接里的 key；
	// 只回 placement 含 screen 的公告，管理员显式勾选才会上屏。
	g.GET("/display/announcements", controller.GetScreenAnnouncements)
	// 控制台公告：需要登录。从 /api/status 摘出来的，那个接口是匿名的。
	g.GET("/announcements/feed", middleware.UserAuth(), controller.ListConsoleAnnouncements)
	// 归档：含已过期的公告，需要登录。过期即丢的是「面板口径」，不是归档。
	g.GET("/announcements/archive", middleware.UserAuth(), controller.ListAnnouncementArchive)

	group := g.Group("/announcements")
	group.Use(middleware.RootAuth())
	{
		group.GET("", controller.ListAnnouncements)
		group.POST("", controller.CreateAnnouncement)
		/* APIDUO:notice-merge:BEGIN */
		// 旧「系统公告」的收口：读一次原文决定要不要显示导入条，导入是一次性动作。
		// 放在 root 组里 —— 公告页本来就只有 root 能进。
		group.GET("/legacy-notice", controller.GetLegacyNotice)
		group.POST("/import-notice", controller.ImportLegacyNotice)
		/* APIDUO:notice-merge:END */
		group.PATCH("/:id", controller.UpdateAnnouncement)
		group.DELETE("/:id", controller.DeleteAnnouncement)
	}
}

func registerApiduoAppearance(g *gin.RouterGroup) {
	// Public by design: the effect is drawn on apiduo's own surfaces, some of
	// which render before sign-in. The reply carries a colour and three
	// numbers, so there is nothing here to keep from an anonymous visitor.
	g.GET("/appearance", controller.GetApiduoAppearance)
}

func registerApiduoDynamicNav(g *gin.RouterGroup) {
	// Stored in the existing option table (CustomNavApps), so no schema
	// change is involved. Reads are authenticated: entries may point at
	// internal hosts that must not be exposed to anonymous visitors.
	g.GET("/nav_apps", middleware.UserAuth(), controller.GetNavApps)
	// Editing uses RootAuth to match the option endpoints: these entries are
	// global appearance configuration, the same class as SidebarModulesAdmin.
	g.GET("/nav_apps/all", middleware.RootAuth(), controller.GetAllNavApps)
	g.PUT("/nav_apps", middleware.RootAuth(), controller.SaveNavApps)
}

func registerApiduoSkAnalytics(g *gin.RouterGroup) {
	// SK x model x user cross-section over quota_data. Admin-scoped to match
	// /api/data: that endpoint already exposes every user's usage to admins,
	// so this adds no new reach. The token key is masked server-side.
	g.GET("/data/sk", middleware.AdminAuth(), controller.GetSkQuotaDates)
	// Self-scoped variant for resellers: the owner boundary comes from the
	// session, so it is safe for every logged-in user.
	g.GET("/data/sk/self", middleware.UserAuth(), controller.GetSelfSkQuotaDates)
}

func registerApiduoCapacityForecast(g *gin.RouterGroup) {
	// Daily series feeding the capacity planner and the balance runway. Same
	// reach as /api/data/sk; /self is scoped to the caller's own rows.
	g.GET("/data/series", middleware.AdminAuth(), controller.GetUsageSeries)
	g.GET("/data/series/self", middleware.UserAuth(), controller.GetSelfUsageSeries)
	// Per-user balance + daily series for the retention board.
	g.GET("/data/user-balances", middleware.AdminAuth(), controller.GetUserBalanceSeries)
}

// registerApiduoOps 注册服务质量接口。
//
// 与 /growth 分开而不是塞进它的子路径：两者服务的时间尺度差两个数量级
// （分钟级排障 vs 天级运营），路径上也应该能看出来。
func registerApiduoOps(g *gin.RouterGroup) {
	opsRoute := g.Group("/ops")
	opsRoute.Use(middleware.AdminAuth())
	{
		opsRoute.GET("/series", controller.GetOpsSeries)
		opsRoute.GET("/breakdown", controller.GetOpsBreakdown)
		opsRoute.GET("/clusters", controller.GetOpsClusters)
		opsRoute.GET("/changes", controller.GetOpsChanges)
		opsRoute.POST("/changes", controller.CreateOpsChange)
		opsRoute.GET("/ratelimits", controller.GetOpsRateLimits)
		opsRoute.GET("/margins", controller.GetOpsMargins)
		opsRoute.GET("/costs", controller.GetOpsChannelCosts)
		opsRoute.PUT("/costs", controller.UpsertOpsChannelCost)
		opsRoute.GET("/shift", controller.GetOpsShift)
		opsRoute.POST("/shift", controller.StartOpsShift)
		opsRoute.GET("/incidents", controller.GetOpsIncidents)
		opsRoute.POST("/incidents", controller.CreateOpsIncident)
		opsRoute.POST("/incidents/:id/claim", controller.ClaimOpsIncident)
		opsRoute.POST("/incidents/:id/close", controller.CloseOpsIncident)
		opsRoute.POST("/incidents/:id/assign", controller.ReassignOpsIncident)
	}
}

func registerApiduoGrowth(g *gin.RouterGroup) {
	// 增长运营：只读派生视图 + 人工动作记录。全部走 AdminAuth，
	// 不进入转发路径，也不读写 users.group。
	growthRoute := g.Group("/growth")
	growthRoute.Use(middleware.AdminAuth())
	{
		growthRoute.GET("/overview", controller.GetGrowthOverview)
		growthRoute.GET("/users", controller.GetGrowthUsers)
		growthRoute.GET("/users/:id", controller.GetGrowthProfile)
		growthRoute.PUT("/users/:id/tier", controller.UpdateGrowthUserTier)
		growthRoute.POST("/users/:id/touches", controller.CreateGrowthTouch)
		growthRoute.GET("/alerts", controller.GetGrowthAlerts)
		growthRoute.POST("/alerts/:userId/:kind/status", controller.UpdateGrowthAlertStatus)
		growthRoute.GET("/batches", controller.GetGrowthBatches)
		growthRoute.POST("/batches", controller.CreateGrowthBatch)
		growthRoute.POST("/batches/:id/stop", controller.StopGrowthBatch)
		growthRoute.GET("/models", controller.GetGrowthModels)
		growthRoute.GET("/settings", controller.GetGrowthSettings)
		growthRoute.PUT("/settings", controller.UpdateGrowthSettings)
		growthRoute.POST("/recompute", controller.RecomputeGrowth)
	}
}

func registerApiduoTrace(g *gin.RouterGroup) {
	// Trace jump-link config for the log page. AdminAuth because
	// /api/status is public-by-design and must not leak the internal
	// Langfuse host.
	g.GET("/apiduo/trace/config", middleware.AdminAuth(), controller.GetApiduoTraceConfig)
	// detail/ is a literal segment on purpose: Gin panics when a static and a
	// wildcard segment share a level, so /apiduo/trace/:id cannot coexist with
	// /apiduo/trace/config.
	g.GET("/apiduo/trace/detail/:trace_id", middleware.AdminAuth(), controller.GetApiduoTraceDetail)
	g.GET("/apiduo/trace/detail/:trace_id/meta", middleware.AdminAuth(), controller.GetApiduoTraceMeta)
	g.GET("/apiduo/trace/detail/:trace_id/io", middleware.AdminAuth(), controller.GetApiduoTraceIO)
	// 图片外置后的唯一公开入口：URL 写在 span 正文里，Langfuse 是从另一个
	// 源、没有 apiduo 会话去加载它的。id 由 Langfuse 按内容生成、不可枚举。
	g.GET("/apiduo/trace/media/:media_id", controller.GetApiduoTraceMedia)
}

// 月度账单：一个账期一件事，只读自己；管理员可用 user_id 代客查看。
//
// 投影由服务端判定（默认客户投影，管理员 internal=1 才给内部字段），
// 所以这里不需要额外的 scope：能不能看别人的账单由角色决定，能看到哪些列
// 由服务端的投影规则决定，前端两个参数都改不了。
func registerApiduoBillingStatement(g *gin.RouterGroup) {
	group := g.Group("/billing")
	group.Use(middleware.DisableCache(), middleware.UserAuth())
	{
		// 管理员全站视图。当月未出账时返回空列表，页面据此说明原因。
		group.GET("/statements", controller.ListBillingStatements)
		group.GET("/statement", controller.GetBillingStatement)
		group.GET("/statement/lines", controller.ListBillingStatementLines)
		// 生成或取出归档文件，返回签名下载地址；文件本体走 /api/export/files。
		group.GET("/statement/export", controller.ExportBillingStatement)
		// 手动补跑出账与运行状态（管理员）：窗口外失败、或修完 bug 要立刻重算。
		group.POST("/issue", controller.IssueBillingStatement)
		group.GET("/issue", controller.GetBillingIssueStatus)
	}
}

// 模型目录的回填：把「渠道在服务、元数据表里却没有」的模型补成空行，
// 否则运营在后台看不到它们，也就无从填描述。
//
// 挂在 /models 下而不是新开一组，是因为它操作的对象就是 models 表；用管理员鉴权，
// 它写库，且一次会插入几十行。
func registerApiduoModelCatalog(g *gin.RouterGroup) {
	group := g.Group("/models")
	group.Use(middleware.AdminAuth())
	{
		group.POST("/backfill", controller.BackfillModelMeta)
		group.POST("/upsert", controller.UpsertModelMeta)
	}
}

func registerApiduoModelLifecycle(g *gin.RouterGroup) {
	group := g.Group("/apiduo/admin/model-lifecycle", middleware.DisableCache(), middleware.AdminAuth())
	group.GET("/models", controller.ListModelLifecycle)
	group.POST("/actions", controller.ModelLifecycleAction)
	group.POST("/scan", controller.RunModelLifecycleScan)
	group.GET("/promotions", controller.ListPromotions)
	group.POST("/promotions", controller.CreatePromotion)
	group.PUT("/promotions/:id", controller.UpdatePromotion)
	group.DELETE("/promotions/:id", controller.DeletePromotion)
	group.GET("/settings", controller.GetLifecycleSettings)
	group.PUT("/settings", controller.UpdateLifecycleSettings)
}

func registerApiduoModelContract(g *gin.RouterGroup) {
	if common.IsMasterNode {
		if err := model.EnsureModelContractSchema(); err != nil {
			common.SysError(common.LogText("model contract migration failed: %v", err))
		} else {
			// Pricing warms up before route registration, so republish after migration.
			model.RefreshPricing()
		}
	}
	group := g.Group("/apiduo/model-contracts", middleware.DisableCache(), middleware.AdminAuth())
	group.GET("/templates", controller.GetModelContractTemplates)
	group.GET("", controller.GetModelContract)
	group.POST("/preview", controller.PreviewModelContract)
	group.PUT("/:modelId", controller.PutModelContract)
	group.DELETE("/:modelId", controller.DeleteModelContract)
	// APIDUO:unified-metadata:BEGIN
	group.POST("/migrate-preview", controller.PreviewModelMetadataMigration)
	group.POST("/migrate-apply", controller.ApplyModelMetadataMigration)

}

func registerPublicModelCatalog(g *gin.RouterGroup) {
	// No DisableCache(): handler writes Cache-Control: private, max-age=0, must-revalidate
	// plus ETag so If-None-Match yields 304.
	g.GET("/apiduo/model-catalog", middleware.HeaderNavModuleAuth("pricing"), controller.GetPublicModelCatalog)
}

func registerApiduoModelAuthoring(g *gin.RouterGroup) {
	group := g.Group("/apiduo/model-authoring", middleware.DisableCache(), middleware.AdminAuth())
	group.GET("/gaps", controller.GetModelAuthoringGaps)
	group.GET("/guide", controller.GetModelAuthoringGuide)
}

// Coding Plan 订阅套餐：用户侧读接口在 /api/apiduo/coding-plans 与
// /api/apiduo/coding-plan，配置页的读写接口在 /api/apiduo/admin/coding。
// 计划本身仍是 SubscriptionPlan 行，下单与支付继续走 /api/subscription/*，
// 这里只读写 Coding 专属字段与全局开关，不改上游路由。
func registerApiduoCodingPlan(g *gin.RouterGroup) {
	// 匿名落地页看价接口：不挂 UserAuth，不登记 PAT scope；沿用全局限流 + 禁缓存。
	g.GET("/apiduo/coding-plans/public", middleware.DisableCache(), controller.UserListPublicCodingPlans)
	g.POST("/apiduo/coding-plan/invite/touch", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.UserInviteTouch)

	// 用户侧：登录后可读在售档位与自己生效中的订阅快照，并管理专用令牌（sk-coding-*）。
	userRoute := g.Group("/apiduo")
	userRoute.Use(middleware.DisableCache(), middleware.UserAuth())
	{
		userRoute.GET("/coding-plans", controller.UserListCodingPlans)
		userRoute.GET("/coding-plan", controller.UserGetCodingPlanStatus)
		userRoute.GET("/coding-plan/pool-balances", controller.UserGetSitePoolBalances)
		userRoute.GET("/coding-plan/remind-pref", controller.GetUserSiteRemindPref)
		userRoute.PUT("/coding-plan/remind-pref", controller.PutUserSiteRemindPref)
		userRoute.GET("/coding-plan/usage", controller.UserGetCodingPlanUsage)
		userRoute.GET("/coding-plan/invite/self", controller.UserInviteSelf)
		userRoute.POST("/coding-plan/invite/bind", middleware.CriticalRateLimit(), controller.UserInviteBind)
		userRoute.POST("/coding-plan/invite/claim", controller.UserInviteClaim)
		userRoute.GET("/coding-plan/invite/coupons", controller.UserInviteCoupons)
		userRoute.POST("/coding-plan/invite/quote", controller.UserInviteQuote)
		userRoute.GET("/coding-plan/tokens", controller.UserListCodingPlanTokens)
		userRoute.POST("/coding-plan/tokens", middleware.CriticalRateLimit(), controller.UserCreateCodingPlanToken)
		userRoute.PATCH("/coding-plan/tokens/:id", controller.UserUpdateCodingPlanToken)
		userRoute.POST("/coding-plan/tokens/:id/revoke", controller.UserRevokeCodingPlanToken)
		userRoute.POST("/coding-plan/subscriptions/:id/reset", controller.UserResetCodingPlanSubscription)
		// APIDUO:coding-team:BEGIN
		userRoute.GET("/coding-plan/subscriptions/:id/usage", controller.UserGetCodingPlanSubscriptionUsage)
		userRoute.GET("/coding-plan/subscriptions/:id/usage/logs", controller.UserGetCodingPlanSubscriptionUsageLogs)
		userRoute.GET("/coding-plan/subscriptions/:id/usage/export", controller.UserGetCodingPlanSubscriptionUsageExport)
		userRoute.GET("/coding-plan/subscriptions/:id/seats", controller.UserListCodingPlanSeats)
		userRoute.POST("/coding-plan/subscriptions/:id/seats", controller.UserCreateCodingPlanSeat)
		userRoute.PATCH("/coding-plan/subscriptions/:id/seats/:seatId", controller.UserUpdateCodingPlanSeat)
		userRoute.POST("/coding-plan/subscriptions/:id/seats/:seatId/suspend", controller.UserSuspendCodingPlanSeat)
		userRoute.POST("/coding-plan/subscriptions/:id/seats/:seatId/resume", controller.UserResumeCodingPlanSeat)
		userRoute.POST("/coding-plan/subscriptions/:id/seats/:seatId/archive", controller.UserArchiveCodingPlanSeat)
		// APIDUO:coding-team:END
	}

	group := g.Group("/apiduo/admin/coding")
	group.Use(middleware.DisableCache(), middleware.AdminAuth())
	{
		group.GET("/readiness", controller.AdminGetCodingPlanReadiness)
		group.GET("/invite/settings", controller.AdminGetInviteSettings)
		group.PUT("/invite/settings", controller.AdminUpdateInviteSettings)
		group.GET("/invite/rewards", controller.AdminListInviteRewards)
		group.POST("/invite/rewards/:id/void", controller.AdminVoidInviteReward)
		group.DELETE("/plans/:id", controller.AdminDeleteCodingPlan)
		group.GET("/plans", controller.AdminListCodingPlans)
		group.POST("/plans", controller.AdminCreateCodingPlan)
		group.PUT("/plans/:id", controller.AdminUpdateCodingPlan)
		group.PUT("/settings", controller.AdminUpdateCodingPlanSettings)
		group.POST("/subscriptions/:id/resets", controller.AdminGuardSubscriptionOwnerRole(), controller.AdminGrantCodingPlanResets)
		group.POST("/subscriptions/:id/reset", controller.AdminResetCodingPlanSubscription)
		group.PATCH("/subscriptions/:id/concurrency", controller.AdminGuardSubscriptionOwnerRole(), controller.AdminUpdateCodingPlanConcurrency)
		// 用户详情抽屉专用的开通/作废入口：带 canManageTargetRole 角色校验（不改动上游通用订阅接口，避免越权与合并面增量）
		group.POST("/users/:id/subscriptions", controller.AdminGrantUserCodingPlan)
		group.POST("/subscriptions/:id/cancel", controller.AdminInvalidateUserCodingSubscription)
		// APIDUO:coding-team:BEGIN
		group.POST("/subscriptions/:id/gate/rebuild", controller.AdminRebuildCodingPlanGate)
		group.GET("/subscriptions/:id/uncertain-reservations", controller.AdminListCodingPlanUncertain)
		group.POST("/subscriptions/:id/uncertain-reservations/:requestId/resolve", controller.AdminResolveCodingPlanUncertain)
		group.GET("/subscriptions/:id/ledger/reconcile", controller.AdminGetCodingPlanLedgerReconcile)
		// APIDUO:coding-team:END
	}
}

// 联系与客服：公开读接口与需求单提交走匿名限流，管理接口统一 RootAuth（PAT 由自有 init 声明 contact:read / contact:write scope）。
func registerApiduoContact(g *gin.RouterGroup) {
	g.GET("/apiduo/contact", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetPublicContactConfig)
	g.POST("/apiduo/contact-inquiries",
		middleware.CriticalRateLimit(),
		middleware.AnonymousRequestBodyLimit(),
		middleware.TurnstileCheck(),
		controller.CreatePublicContactInquiry,
	)

	admin := g.Group("/apiduo/admin", middleware.DisableCache(), middleware.RootAuth())
	{
		admin.GET("/contact-setting", controller.GetContactSettingAdmin)
		admin.PUT("/contact-setting/draft", controller.UpdateContactDraft)
		admin.POST("/contact-setting/preview", controller.PreviewContactDraft)
		admin.POST("/contact-setting/publish", controller.PublishContactSetting)
		admin.POST("/contact-setting/rollback", controller.RollbackContactSetting)
		admin.GET("/contact-setting/releases", controller.ListContactReleasesAdmin)
		admin.GET("/contact-setting/releases/:revision", controller.GetContactReleaseAdmin)
		admin.GET("/contact-setting/health", controller.GetContactHealth)
		admin.GET("/contact-setting/guide", controller.GetContactGuide)
		admin.GET("/contact-inquiries", controller.ListContactInquiriesAdmin)
		admin.PATCH("/contact-inquiries/:id", controller.UpdateContactInquiryAdmin)
	}
}
