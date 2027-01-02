package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// PhoneOnlyRegisterHostGuard enforces server-side per-host auth policy on upstream
// auth endpoints WITHOUT adding upstream marker blocks:
//   - POST /api/user/register: blocked when password_register is disabled on this Host
//     (via hot ApiduoHostAuthPolicies or legacy PHONE_ONLY_REGISTER_HOSTS).
//   - POST /api/user/login: blocked when password_login is disabled on this Host
//     via hot ApiduoHostAuthPolicies.
//
// Hot policy lives in options["ApiduoHostAuthPolicies"], so changes take effect in-memory
// immediately and propagate to peer instances in ~3s — NO container restart required.
func PhoneOnlyRegisterHostGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost {
			switch c.FullPath() {
			case "/api/user/register":
				if service.PhonePasswordRegisterForbidden(c.Request.Host) {
					common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password registration is disabled on this site; please register with phone SMS or WeChat"))
					c.Abort()
					return
				}
			case "/api/user/login":
				if !service.HostPasswordLoginAllowed(c.Request.Host) {
					common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Password login is disabled on this site; please use phone SMS or WeChat"))
					c.Abort()
					return
				}
			}
		}
		c.Next()
	}
}
