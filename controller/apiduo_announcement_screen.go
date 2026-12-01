package controller

import (
	"crypto/subtle"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
)

// GetScreenAnnouncements 是 TV 大屏的数据源，免登录。
//
// 大屏挂在物理空间（前台、办公室、走廊），浏览器没法替它登录，所以用
// screen_key 授权：管理员在内容设置里生成一串随机 key，把 /display?k=<key>
// 的链接投到那块屏上。
//
// 两种失败都回同一个 404：key 未配置，或者 key 不对。区别对待会让探测者
// 知道「这台站有没有开大屏」，而这个信息没有对外价值。
func GetScreenAnnouncements(c *gin.Context) {
	expected := console_setting.GetScreenKey()
	provided := c.Query("k")
	if expected == "" || provided == "" ||
		subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "not found"})
		return
	}

	items := console_setting.GetScreenAnnouncements()
	if items == nil {
		items = []map[string]any{}
	}

	// 30 秒缓存：一块屏一分钟轮询两次，没必要每次都回源；
	// 再长就会有「公告撤了屏幕上还在」的窗口。
	c.Header("Cache-Control", "public, max-age=30")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"site_name":    common.SystemName,
			"server_time":  common.GetTimestamp(),
			"items":        items,
			"poll_seconds": 60,
		},
	})
}
