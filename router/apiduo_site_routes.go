package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// registerApiduoSiteMatrix registers multi-site configuration center and site-context APIs.
// All paths live under /api/apiduo/* (allowed prefix). Declared in middleware/apiduo_site_routes.go.
func registerApiduoSiteMatrix(g *gin.RouterGroup) {
	// Public site context (anonymous read; returns null site_context on non-site hosts)
	g.GET("/apiduo/site-context", middleware.DisableCache(), controller.PublicGetSiteContext)

	// RootAdmin session OR scoped PAT management endpoints for the site matrix (hosted on full surface admin console).
	// Machine self-description endpoints live in a separate group to avoid any static/param route ambiguity.
	sm := g.Group("/apiduo/admin/site-matrix", middleware.DisableCache(), middleware.RootAuth())
	{
		sm.GET("/guide", controller.AdminSiteMatrixGuide)
		sm.GET("/schema", controller.AdminSiteMatrixSchema)
		sm.GET("/health", controller.AdminSiteMatrixHealth)
	}

	admin := g.Group("/apiduo/admin/sites", middleware.DisableCache(), middleware.RootAuth())
	{
		admin.GET("", controller.AdminListSiteProfiles)
		admin.POST("", middleware.CriticalRateLimit(), controller.AdminCreateSiteProfile)
		admin.GET("/:site_key", controller.AdminGetSiteProfile)
		admin.PUT("/:site_key/draft", controller.AdminSaveSiteProfileDraft)
		admin.POST("/:site_key/preflight", controller.AdminPreflightSiteProfile)
		admin.POST("/:site_key/publish", middleware.CriticalRateLimit(), controller.AdminPublishSiteProfile)
		admin.POST("/:site_key/rollback", middleware.CriticalRateLimit(), controller.AdminRollbackSiteProfile)
		admin.POST("/:site_key/enabled", controller.AdminSetSiteProfileEnabled)
		admin.POST("/:site_key/plans", middleware.CriticalRateLimit(), controller.AdminUpsertSitePlan)
		admin.GET("/:site_key/notify-config", controller.GetSiteNotifyConfigHandler)
		admin.PUT("/:site_key/notify-config", middleware.CriticalRateLimit(), controller.SaveSiteNotifyConfigHandler)
		admin.POST("/:site_key/notify-config/test-sms", middleware.CriticalRateLimit(), controller.TestSiteNotifySMSHandler)
	}

	// Agent-first pool reminder operations (root session or PAT site:read / site:write)
	poolAdmin := g.Group("/apiduo/admin/site-pools", middleware.DisableCache(), middleware.RootAuth())
	{
		poolAdmin.POST("/remind", middleware.CriticalRateLimit(), controller.AdminRunSitePoolReminders)
		poolAdmin.GET("/remind/preview", controller.AdminPreviewSitePoolReminders)
	}

	// Per-pool query & safe quota deduction: admin session (AdminAuth + canManageTargetRole) OR PAT site:read/site:write.
	poolAdjustAdmin := g.Group("/apiduo/admin/site-pools", middleware.DisableCache(), middleware.AdminAuth())
	{
		poolAdjustAdmin.GET("/:id/summary", controller.AdminSitePoolAdjustSummary)
		poolAdjustAdmin.POST("/:id/adjust", middleware.CriticalRateLimit(), controller.AdminAdjustSitePoolQuota)
		poolAdjustAdmin.GET("/:id/adjustments", controller.AdminListSitePoolAdjustments)
	}

	// WorkBuddy client model manifest with credits labels (sk-coding API key; non-subscription keys get 403)
	wb := g.Group("/apiduo/client-config", middleware.DisableCache(), middleware.TokenAuth())
	{
		wb.GET("/workbuddy", controller.UserGetWorkBuddyClientConfig)
	}
}
