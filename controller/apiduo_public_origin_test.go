package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicStatusServerAddressIsolatesCodingSurface(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://jieapi.cn"
	t.Cleanup(func() { system_setting.ServerAddress = prevServerAddress })

	t.Setenv(common.ApiduoSurfaceEnv, "")
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "")
	t.Setenv(common.ApiduoCodingHostsEnv, "tokenduo.cn")
	common.ResetBrandSitesForTest()
	t.Cleanup(func() { common.ResetBrandSitesForTest() })

	router := gin.New()
	router.GET("/api/status", GetStatus)
	router.GET("/probe", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"server_address": PublicStatusServerAddress(c)})
	})

	readField := func(path, host string, field string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		if path == "/api/status" {
			data, ok := body["data"].(map[string]any)
			require.True(t, ok)
			val, _ := data[field].(string)
			return val
		}
		val, _ := body[field].(string)
		return val
	}

	// full 主站保持全局 ServerAddress
	assert.Equal(t, "https://jieapi.cn", readField("/api/status", "jieapi.cn", "server_address"))
	assert.Equal(t, "full", readField("/api/status", "jieapi.cn", "surface"))

	// coding 门面命中 APIDUO_CODING_HOSTS：server_address 返回本站公开 origin
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "https://tokenduo.cn")
	assert.Equal(t, "https://tokenduo.cn", readField("/api/status", "tokenduo.cn", "server_address"))
	assert.Equal(t, "coding", readField("/api/status", "tokenduo.cn", "surface"))
	assert.Equal(t, "https://tokenduo.cn", readField("/probe", "tokenduo.cn", "server_address"))

	// 未命中 coding 的其它 Host 不跟随 APIDUO_CODING_PUBLIC_ORIGIN 漂移
	assert.Equal(t, "https://jieapi.cn", readField("/api/status", "jieapi.cn", "server_address"))
}
