package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// PhoneOnlyRegisterHostGuard enforces the server-side rule that on designated hosts
// (PHONE_ONLY_REGISTER_HOSTS / option PhoneOnlyRegisterHosts) new accounts can ONLY be
// created via phone SMS verification or WeChat OAuth — never via username+password
// POST /api/user/register. Existing password accounts can still sign in normally.
// Runs as an apiRouter-level Use middleware (registered in router/apiduo_routes.go)
// so it intercepts upstream /api/user/register without adding an upstream marker block.
func PhoneOnlyRegisterHostGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == "POST" && c.FullPath() == "/api/user/register" {
			if service.PhonePasswordRegisterForbidden(c.Request.Host) {
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password registration is disabled on this site; please register with phone SMS or WeChat"))
				c.Abort()
				return
			}
		}
		c.Next()
	}
}
