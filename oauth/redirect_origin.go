package oauth

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// RedirectBaseForRequest 返回 OAuth 回调应使用的公开 origin（无尾斜杠）。
//
// 请求 Host 命中 coding 门面时：优先 APIDUO_CODING_PUBLIC_ORIGIN，其次 ServerAddress，
// 最后按请求 scheme+host 回落；其余请求（含未配置的 Host）一律使用 ServerAddress，
// 避免任意 Host 头污染 redirect_uri。
func RedirectBaseForRequest(c *gin.Context) string {
	if c != nil && c.Request != nil {
		if site := common.FindBrandSiteByHost(c.Request.Host); site != nil && site.PublicOrigin != "" {
			return site.PublicOrigin
		}
	}
	server := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
	if c == nil || c.Request == nil || common.ApiduoSurfaceForHost(c.Request.Host) != common.SurfaceCoding {
		return server
	}
	if origin := strings.TrimRight(common.ApiduoCodingPublicOrigin(), "/"); origin != "" {
		return origin
	}
	if server != "" {
		return server
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}
