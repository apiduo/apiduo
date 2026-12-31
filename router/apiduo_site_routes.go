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

	// RootAdmin session-only management endpoints for the site matrix (hosted on full surface admin console)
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
	}

	// WorkBuddy client model manifest with credits labels (sk-coding API key; non-subscription keys get 403)
	wb := g.Group("/apiduo/client-config", middleware.DisableCache(), middleware.TokenAuth())
	{
		wb.GET("/workbuddy", controller.UserGetWorkBuddyClientConfig)
	}
}
