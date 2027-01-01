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

func setupSiteMatrixTokenPlanTest(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:site_tokenplan_detail_unique?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SystemTask{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	require.NoError(t, model.EnsureSiteNotifyTables())
	require.NoError(t, model.EnsureSiteUserRemindPrefTables())

	r := gin.New()
	admin := r.Group("/api/apiduo/admin/sites")
	admin.GET("", AdminListSiteProfiles)
	admin.POST("", AdminCreateSiteProfile)
	admin.GET("/:site_key", AdminGetSiteProfile)
	admin.PUT("/:site_key/draft", AdminSaveSiteProfileDraft)
	admin.POST("/:site_key/preflight", AdminPreflightSiteProfile)
	admin.POST("/:site_key/publish", AdminPublishSiteProfile)
	admin.POST("/:site_key/rollback", AdminRollbackSiteProfile)
	admin.POST("/:site_key/enabled", AdminSetSiteProfileEnabled)
	admin.POST("/:site_key/plans", AdminUpsertSitePlan)
	admin.GET("/:site_key/notify-config", GetSiteNotifyConfigHandler)
	admin.PUT("/:site_key/notify-config", SaveSiteNotifyConfigHandler)
	r.GET("/api/apiduo/admin/site-matrix/guide", AdminSiteMatrixGuide)
	r.PUT("/api/apiduo/coding-plan/remind-pref", func(c *gin.Context) {
		c.Set("id", 77001)
		PutUserSiteRemindPref(c)
	})
	r.GET("/api/apiduo/coding-plan/remind-pref", func(c *gin.Context) {
		c.Set("id", 77001)
		GetUserSiteRemindPref(c)
	})
	return r
}

func callSiteAPI(r *gin.Engine, method, path string, body any) (int, map[string]any) {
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
	return w.Code, out
}

func TestSiteMatrixTokenPlanDetailAndReservedKey(t *testing.T) {
	r := setupSiteMatrixTokenPlanTest(t)

	// 1. List has exactly one tokenplan entry
	st, res := callSiteAPI(r, "GET", "/api/apiduo/admin/sites", nil)
	require.Equal(t, http.StatusOK, st)
	items := res["data"].([]any)
	tpCount := 0
	for _, it := range items {
		m := it.(map[string]any)
		if m["site_key"] == model.TokenPlanNotifySiteKey {
			tpCount++
			assert.Equal(t, true, m["notify_only"])
			assert.Equal(t, "gateway_surface", m["kind"])
		}
	}
	assert.Equal(t, 1, tpCount)

	// 2. Detail GET for tokenplan returns 200 and a consistent read-only detail payload
	st, res = callSiteAPI(r, "GET", "/api/apiduo/admin/sites/tokenplan", nil)
	require.Equal(t, http.StatusOK, st, "GET /admin/sites/tokenplan must succeed (listed in GET /admin/sites)")
	require.Equal(t, true, res["success"])
	data := res["data"].(map[string]any)
	assert.Equal(t, "tokenplan", data["site_key"])
	assert.Equal(t, true, data["enabled"])
	assert.Equal(t, "gateway_surface", data["kind"])
	assert.Equal(t, true, data["notify_only"])
	assert.Equal(t, float64(0), data["lock_revision"])
	assert.Equal(t, float64(0), data["live_version"])
	assert.Nil(t, data["live"])
	assert.NotNil(t, data["revisions"], "revisions must be an empty array (not null) for Agent/TS consumers")
	assert.Empty(t, data["revisions"])
	draft := data["draft"].(map[string]any)
	assert.Equal(t, "tokenplan", draft["site_key"])

	// Case-insensitive detail URL returns canonical site_key='tokenplan'
	st, res = callSiteAPI(r, "GET", "/api/apiduo/admin/sites/TokenPlan", nil)
	require.Equal(t, http.StatusOK, st)
	assert.Equal(t, "tokenplan", res["data"].(map[string]any)["site_key"])

	// Unrelated unknown site still returns 404 SITE_NOT_FOUND
	st, res = callSiteAPI(r, "GET", "/api/apiduo/admin/sites/no-such-site", nil)
	assert.Equal(t, http.StatusNotFound, st)
	assert.Equal(t, "SITE_NOT_FOUND", res["code"])

	// 3. Cannot create a real site profile claiming reserved key 'tokenplan' (any casing)
	for _, key := range []string{"tokenplan", "TokenPlan", "TOKENPLAN"} {
		st, res = callSiteAPI(r, "POST", "/api/apiduo/admin/sites", map[string]any{
			"site_key": key, "ecosystem": "workbuddy", "host": "tp-reserved-claim.apiduo.cn",
		})
		assert.Equal(t, http.StatusBadRequest, st, "creating reserved site_key %q must be rejected", key)
		assert.Equal(t, "TOKENPLAN_NOTIFY_ONLY", res["code"], "body=%v", res)
	}
	var profCount int64
	require.NoError(t, model.DB.Model(&model.SiteProfile{}).Where("LOWER(site_key) = ?", "tokenplan").Count(&profCount).Error)
	assert.Zero(t, profCount, "reserved tokenplan site profile must never be persisted")
	_, _, err := model.CreateSiteProfileDraft(t.Context(), "tokenplan", model.EcosystemWorkBuddy, "tp-direct.apiduo.cn", "", "test")
	require.Error(t, err, "model.CreateSiteProfileDraft must also reject reserved tokenplan key directly")

	// 4. ALL mutating site-plan/profile endpoints on tokenplan (including upsert_plan) return 400 TOKENPLAN_NOTIFY_ONLY
	mutating := []struct{ method, path string }{
		{"PUT", "/api/apiduo/admin/sites/tokenplan/draft"},
		{"POST", "/api/apiduo/admin/sites/tokenplan/preflight"},
		{"POST", "/api/apiduo/admin/sites/tokenplan/publish"},
		{"POST", "/api/apiduo/admin/sites/tokenplan/rollback"},
		{"POST", "/api/apiduo/admin/sites/tokenplan/enabled"},
		{"POST", "/api/apiduo/admin/sites/tokenplan/plans"},
	}
	for _, m := range mutating {
		st, res = callSiteAPI(r, m.method, m.path, map[string]any{"title": "x"})
		assert.Equal(t, http.StatusBadRequest, st, "%s %s", m.method, m.path)
		assert.Equal(t, "TOKENPLAN_NOTIFY_ONLY", res["code"], "%s %s body=%v", m.method, m.path, res)
	}

	// 5. Notify config save/read normalizes casing so GET, PUT and engine LoadSiteNotifyConfig never diverge
	en := true
	st, res = callSiteAPI(r, "PUT", "/api/apiduo/admin/sites/TokenPlan/notify-config", map[string]any{
		"enabled": en, "expiry_days": []int{3, 1}, "low_balance_percent": 12, "allow_sms": false,
	})
	require.Equal(t, http.StatusOK, st, res)
	st, res = callSiteAPI(r, "GET", "/api/apiduo/admin/sites/tokenplan/notify-config", nil)
	require.Equal(t, http.StatusOK, st)
	cfgRead := res["data"].(map[string]any)["config"].(map[string]any)
	assert.Equal(t, "tokenplan", cfgRead["site_key"])
	assert.Equal(t, true, cfgRead["enabled"])
	cfgUpper := model.LoadSiteNotifyConfig("TOKENPLAN")
	assert.Equal(t, true, cfgUpper.Enabled)
	assert.Equal(t, "tokenplan", cfgUpper.SiteKey)

	// 6. Remind preference set via mixed-case tokenplan reads back identically via lowercase and mixed-case
	st, res = callSiteAPI(r, "PUT", "/api/apiduo/coding-plan/remind-pref", map[string]any{
		"site_key": "TokenPlan", "remind_enabled": false,
	})
	require.Equal(t, http.StatusOK, st, res)
	for _, q := range []string{"tokenplan", "TokenPlan", "TOKENPLAN"} {
		st, res = callSiteAPI(r, "GET", "/api/apiduo/coding-plan/remind-pref?site_key="+q, nil)
		require.Equal(t, http.StatusOK, st)
		d := res["data"].(map[string]any)
		assert.Equal(t, "tokenplan", d["site_key"])
		assert.Equal(t, false, d["remind_enabled"])
	}

	// 7. Guide documents detail read + reserved key semantics
	st, res = callSiteAPI(r, "GET", "/api/apiduo/admin/site-matrix/guide", nil)
	require.Equal(t, http.StatusOK, st)
	require.NotNil(t, res["data"])
	guideRules := res["data"].(map[string]any)["rules"].([]any)
	foundRule := false
	for _, rAny := range guideRules {
		s, _ := rAny.(string)
		if bytes.Contains([]byte(s), []byte("TOKENPLAN_NOTIFY_ONLY")) && bytes.Contains([]byte(s), []byte("GET /api/apiduo/admin/sites/tokenplan")) {
			foundRule = true
		}
	}
	assert.True(t, foundRule, "guide rules must document GET detail behavior for tokenplan")

}
