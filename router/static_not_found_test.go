package router

import (
	"embed"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestWebRouterReturns404ForMissingStaticAssets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	assets := WebAssets{BuildFS: embed.FS{}, IndexPage: []byte("<html>app-shell</html>")}

	engine := gin.New()
	SetWebRouter(engine, assets, func(c *gin.Context) { c.Next() })

	for _, path := range []string{
		"/static/js/old-hash-missing.js",
		"/static/css/old-hash-missing.css",
		"/static/async/does-not-exist.js",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
		assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store", path)
	}

	// SPA 页面路由仍回退 index.html
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pricing", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "app-shell")
}
