package controller

import (
	/* APIDUO:coding-domain:BEGIN */
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	/* APIDUO:coding-domain:END */)

/* APIDUO:coding-domain:BEGIN */
func paymentReturnPath(c *gin.Context, suffix string) string {
	if c == nil || c.Request == nil {
		if common.ApiduoSurface() == common.SurfaceCoding {
			if strings.HasPrefix(suffix, "/wallet") {
				suffix = "/console" + strings.TrimPrefix(suffix, "/wallet")
			}
			if strings.HasPrefix(suffix, "/coding-plan/console") {
				suffix = "/console" + strings.TrimPrefix(suffix, "/coding-plan/console")
			}
		}
		return strings.TrimRight(system_setting.ServerAddress, "/") + suffix
	}
	if common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
		if strings.HasPrefix(suffix, "/wallet") {
			suffix = "/console" + strings.TrimPrefix(suffix, "/wallet")
		}
		if strings.HasPrefix(suffix, "/coding-plan/console") {
			suffix = "/console" + strings.TrimPrefix(suffix, "/coding-plan/console")
		}
		return strings.TrimRight(CodingPublicOriginForRequest(c), "/") + suffix
	}
	return strings.TrimRight(system_setting.ServerAddress, "/") + suffix
}
func paymentCallbackBaseForRequest(c *gin.Context) string {
	if c != nil && c.Request != nil && common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
		return CodingPublicOriginForRequest(c)
	}
	return service.GetCallbackAddress()
}

/* APIDUO:coding-domain:END */
