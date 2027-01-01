package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

// P0-f trust-anchor step-up routes.
// Mounted via init() append onto apiduoModules so upstream router/apiduo_routes.go
// stays byte-for-byte untouched.
func init() {
	apiduoModules = append(apiduoModules, apiduoModule{
		name: "trust-stepup",
		register: func(g *gin.RouterGroup) {
			group := g.Group("/apiduo/security", middleware.RootAuth(), middleware.DisableCache(), middleware.CriticalRateLimit())
			group.POST("/trust-stepup", controller.IssueTrustStepUp)
		},
	})
}
