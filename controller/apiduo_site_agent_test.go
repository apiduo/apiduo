package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteAdminConflictAndGuideSchema(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev })
	require.NoError(t, model.EnsureSiteProfileSchema())

	r := gin.New()
	r.POST("/api/apiduo/admin/sites", AdminCreateSiteProfile)
	r.PUT("/api/apiduo/admin/sites/:site_key/draft", AdminSaveSiteProfileDraft)
	r.GET("/api/apiduo/admin/site-matrix/guide", AdminSiteMatrixGuide)
	r.GET("/api/apiduo/admin/site-matrix/schema", AdminSiteMatrixSchema)
	r.GET("/api/apiduo/admin/site-matrix/health", AdminSiteMatrixHealth)

	do := func(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}

	w, res := do("POST", "/api/apiduo/admin/sites", map[string]any{"site_key": "wb-test", "ecosystem": "workbuddy", "host": "wb-test.apiduo.cn"})
	require.Equal(t, http.StatusOK, w.Code, res)
	lock := res["data"].(map[string]any)["lock_revision"].(float64)

	// Missing site -> 404 with code SITE_NOT_FOUND
	w, res = do("PUT", "/api/apiduo/admin/sites/nope/draft", map[string]any{"expected_lock_revision": 1, "doc": map[string]any{}})
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "SITE_NOT_FOUND", res["code"])

	// Stale lock -> 409 SITE_REVISION_CONFLICT with current_lock_revision
	doc := map[string]any{}
	raw, _ := json.Marshal(model.SiteProfileDoc{})
	_ = json.Unmarshal(raw, &doc)
	detailLock := lock
	w, _ = do("GET", "/api/apiduo/admin/site-matrix/health", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	// fetch draft
	_ = detailLock
	draft := map[string]any{}
	_ = json.Unmarshal([]byte(`{"site_key":"wb-test","ecosystem":"workbuddy","template_key":"credits-v1","surface":"coding","hosts":["wb-test.apiduo.cn"],"public_origin":"https://wb-test.apiduo.cn","brand":{"site_name":"WB"},"unit":{"kind":"credits","unit_label":"积分","quota_per_unit":500000},"auth":{"auth_methods":["password"]},"settlement":{"methods":["alipay"],"allow_balance_pay":false},"models":[{"public_id":"m1","target_id":"m1","enabled":true,"pin_credits":2,"pout_credits":8}]}`), &draft)
	// use full GET draft
	// update once with correct lock to bump lock_revision, then reuse old lock
	w, res = do("PUT", "/api/apiduo/admin/sites/wb-test/draft", map[string]any{"expected_lock_revision": lock, "doc": draft})
	require.Equal(t, http.StatusOK, w.Code, res)
	w, res = do("PUT", "/api/apiduo/admin/sites/wb-test/draft", map[string]any{"expected_lock_revision": lock, "doc": draft})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "SITE_REVISION_CONFLICT", res["code"])
	data := res["data"].(map[string]any)
	assert.Equal(t, lock+1, data["current_lock_revision"])

	// guide & schema self-describing
	w, res = do("GET", "/api/apiduo/admin/site-matrix/guide", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, res["success"].(bool))
	w, res = do("GET", "/api/apiduo/admin/site-matrix/schema", nil)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, res["success"].(bool))
}
