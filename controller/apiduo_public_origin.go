package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// PublicStatusServerAddress 返回下发给前端 /api/status 的 server_address。
//
// full 门面保持实例配置的 ServerAddress；coding 门面返回本站公开 origin
// （BrandSite.PublicOrigin -> APIDUO_CODING_PUBLIC_ORIGIN -> ServerAddress），
// 避免模型广场 API 示例、聊天客户端跳转、CC Switch 等读取 server_address 的功能
// 在独立品牌站下串到主站域名。
func PublicStatusServerAddress(c *gin.Context) string {
	if c != nil && c.Request != nil && common.ApiduoSurfaceForHost(c.Request.Host) == common.SurfaceCoding {
		if origin := strings.TrimRight(strings.TrimSpace(CodingPublicOriginForRequest(c)), "/"); origin != "" {
			return origin
		}
	}
	return strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
}
