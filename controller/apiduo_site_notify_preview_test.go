package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSiteNotifyPreviewMatchesConfigAndEngineRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:site_notify_preview_ctrl_unique?mode=memory&cache=shared"), &gorm.Config{})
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
	r.GET("/api/apiduo/admin/site-pools/remind/preview", AdminPreviewSitePoolReminders)
	r.POST("/api/apiduo/admin/site-pools/remind", AdminRunSitePoolReminders)
	r.PUT("/api/apiduo/admin/sites/:site_key/notify-config", SaveSiteNotifyConfigHandler)
	r.GET("/api/apiduo/admin/sites/:site_key/notify-config", GetSiteNotifyConfigHandler)
	r.GET("/api/apiduo/admin/site-matrix/health", AdminSiteMatrixHealth)
	r.PUT("/api/apiduo/coding-plan/remind-pref", func(c *gin.Context) {
		c.Set("id", 9101)
		PutUserSiteRemindPref(c)
	})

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

	// Clean stale state if shared memory file reused
	db.Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.SiteNotifyConfig{})
	var prevSubs []model.UserSubscription
	db.Unscoped().Where("site_key IN ?", []string{"np-on", "np-off"}).Find(&prevSubs)
	for _, ps := range prevSubs {
		db.Where("user_subscription_id = ?", ps.Id).Delete(&model.SiteSubscriptionPoolMeta{})
	}
	db.Unscoped().Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.UserSubscription{})
	db.Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.SiteUserRemindPref{})
	db.Where("site_key = ?", "np-on").Delete(&model.SiteProfile{})
	db.Where("username LIKE ?", "np-user-%").Delete(&model.User{})

	u1 := model.User{Id: 9101, Username: "np-user-1", Password: "x", AffCode: "np-aff-9101", Role: 1, Status: common.UserStatusEnabled}
	u2 := model.User{Id: 9102, Username: "np-user-2", Password: "x", AffCode: "np-aff-9102", Role: 1, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&u1).Error)
	require.NoError(t, db.Create(&u2).Error)
	t.Cleanup(func() {
		db.Where("id IN ?", []int{9101, 9102}).Delete(&model.User{})
		db.Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.SiteNotifyConfig{})
		var subs []model.UserSubscription
		db.Unscoped().Where("site_key IN ?", []string{"np-on", "np-off"}).Find(&subs)
		for _, s := range subs {
			db.Where("user_subscription_id = ?", s.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		}
		db.Unscoped().Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.UserSubscription{})
		db.Where("site_key IN ?", []string{"np-on", "np-off"}).Delete(&model.SiteUserRemindPref{})
		db.Where("site_key = ?", "np-on").Delete(&model.SiteProfile{})
	})

	now := time.Now().Unix()
	seed := func(sk string, uid int, daysLeft int64, totalQ, usedQ int64) model.UserSubscription {
		s := model.UserSubscription{
			UserId: uid, PlanId: 72, SiteKey: sk, Status: "active",
			StartTime: now - 86400, EndTime: now + daysLeft*86400,
			AmountTotal: totalQ, AmountUsed: usedQ, QuotaPerCredit: 50000, CodingEnabled: true,
		}
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, db.Create(&model.SiteSubscriptionPoolMeta{
			UserSubscriptionId: s.Id, SiteKey: sk, PoolKind: model.CreditPoolKindTopup, UpdatedAt: now,
		}).Error)
		return s
	}

	// np-off: enabled=false -> preview must return 0 items for this site even with pools due
	w, _ := do("PUT", "/api/apiduo/admin/sites/np-off/notify-config", map[string]any{
		"enabled": false, "expiry_days": []int{5, 2}, "low_balance_percent": 30,
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// np-on: custom thresholds expiry_days=[3,1], low_balance_percent=30
	w, _ = do("PUT", "/api/apiduo/admin/sites/np-on/notify-config", map[string]any{
		"enabled": true, "expiry_days": []int{3, 1}, "low_balance_percent": 30,
		"allow_sms": false, "allow_email": false, "allow_webhook": false,
	})
	require.Equal(t, http.StatusOK, w.Code)

	seed("np-off", u1.Id, 1, 500000, 0)
	seed("np-off", u2.Id, 2, 500000, 480000) // 4% remaining < 30%
	seed("np-on", u1.Id, 2, 500000, 0)       // 2d left: within [3,1] -> expiry_3d
	seed("np-on", u1.Id, 5, 500000, 0)       // 5d left: outside [3,1] and not low balance -> NOT previewed
	seed("np-on", u2.Id, 10, 500000, 360000) // 28% remaining < 30% -> low_balance (old hardcoded 10% would miss this!)

	// u1 opts out of np-on via remind-pref endpoint; u2 opts out of np-off explicitly (np-off also disabled)
	w, _ = do("PUT", "/api/apiduo/coding-plan/remind-pref", map[string]any{"site_key": "np-on", "remind_enabled": false})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w, pv := do("GET", "/api/apiduo/admin/site-pools/remind/preview?site_key=np-off", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, pv["data"].(map[string]any)["items"], "np-off has enabled=false -> 0 items expected")

	_, pv = do("GET", "/api/apiduo/admin/site-pools/remind/preview?site_key=np-on", nil)
	items := pv["data"].(map[string]any)["items"].([]any)
	// u1 opted out of np-on, only u2's low_balance on np-on remains
	require.Len(t, items, 1)
	assert.Equal(t, "low_balance", items[0].(map[string]any)["stage"])
	assert.EqualValues(t, u2.Id, items[0].(map[string]any)["user_id"])

	// Re-enable u1 for np-on -> expect exactly 1 expiry_3d for u1's 2d pool, and 1 low_balance for u2's 28% pool
	w, _ = do("PUT", "/api/apiduo/coding-plan/remind-pref", map[string]any{"site_key": "np-on", "remind_enabled": true})
	require.Equal(t, http.StatusOK, w.Code)

	_, pv = do("GET", "/api/apiduo/admin/site-pools/remind/preview?site_key=np-on", nil)
	items = pv["data"].(map[string]any)["items"].([]any)
	require.Len(t, items, 2)
	stages := map[string]bool{}
	for _, it := range items {
		m := it.(map[string]any)
		stages[m["stage"].(string)] = true
	}
	assert.True(t, stages["expiry_3d"], "expected expiry_3d from site custom expiry_days=[3,1], got: %v", items)
	assert.True(t, stages["low_balance"], "expected low_balance from site custom low_balance_percent=30, got: %v", items)

	// Read-only preview must NOT mutate reminder latches:
	var metas []model.SiteSubscriptionPoolMeta
	require.NoError(t, db.Where("site_key = ?", "np-on").Find(&metas).Error)
	for _, m := range metas {
		assert.Equal(t, 0, m.ExpiryRemindStage, "preview must not set expiry_remind_stage")
		assert.False(t, m.LowBalanceReminded, "preview must not set low_balance_reminded")
	}

	// Register minimal draft site profiles for np-on so AdminSiteMatrixHealth iterates it
	_, _, err = model.CreateSiteProfileDraft(t.Context(), "np-on", "workbuddy", "np-on.example.invalid", "", "test")
	require.NoError(t, err)
	var npProf model.SiteProfile
	require.NoError(t, db.Where("site_key = ?", "np-on").First(&npProf).Error)
	t.Cleanup(func() {
		db.Where("site_id = ?", npProf.Id).Delete(&model.SiteProfileRevision{})
		db.Where("site_key = ?", "np-on").Delete(&model.SiteProfile{})
	})
	w, hl := do("GET", "/api/apiduo/admin/site-matrix/health", nil)
	require.Equal(t, http.StatusOK, w.Code)
	foundWarn := false
	for _, row := range hl["data"].([]any) {
		m := row.(map[string]any)
		if m["site_key"] != "np-on" {
			continue
		}
		for _, r := range m["reasons"].([]any) {
			if r.(map[string]any)["code"] == "notify_no_channel" {
				foundWarn = true
			}
		}
	}
	assert.True(t, foundWarn, "expected notify_no_channel warning when all channels disabled, health=%v", hl["data"])
}
