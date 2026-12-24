package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLifecyclePublicPlaza(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Promotion{}))
	prevGroups, prevExport := setting.UserUsableGroups2JSONString(), common.DataExportEnabled
	t.Cleanup(func() {
		model.InvalidatePricingCache()
		common.DataExportEnabled = prevExport
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(prevGroups))
	})
	common.DataExportEnabled = false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"live":2.5}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"live":2}`))
	channel := model.Channel{Name: "plaza", Type: 1, Models: "live,pending,retired", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.UpdateAbilities(db))
	require.NoError(t, db.Create(&[]model.Model{
		{ModelName: "live", Status: 1},
		{ModelName: "pending", Status: 1, ReleaseDate: "2099-01-01"},
		{ModelName: "retired", Status: 1, SunsetDate: "2000-01-01"},
	}).Error)
	require.NoError(t, model.CreatePromotion(&model.Promotion{
		Name: "VIP", Copy: " VIP offer ", Kind: "discount", Factor: 0.8, Groups: "vip", StartAt: 1, EndAt: time.Now().Unix() + 3600, Enabled: true,
	}))
	model.RefreshPricing()
	for _, endpoint := range []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/api/pricing", GetPricing}, {"/api/models", GetModelCatalog},
	} {
		t.Run(endpoint.path, func(t *testing.T) {
			for _, group := range []string{"vip", ""} {
				var response struct {
					Success bool
					Now     int64
					Data    []model.ModelCatalogEntry
				}
				before := time.Now().Unix()
				r := modelManagementRequest(t, func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUserGroup, group)
					endpoint.handler(c)
				}, http.MethodGet, endpoint.path, nil, &response)
				require.True(t, response.Success, r.Body.String())
				assert.GreaterOrEqual(t, response.Now, before)
				assert.LessOrEqual(t, response.Now, time.Now().Unix())
				require.Len(t, response.Data, 1)
				row := response.Data[0]
				assert.Equal(t, "live", row.ModelName)
				require.NotNil(t, row.Lifecycle)
				assert.Equal(t, "sale", row.Lifecycle.State)
				if group == "vip" {
					require.NotNil(t, row.Promo)
					assert.Equal(t, "VIP offer", row.Promo.Label)
					assert.Equal(t, []string{"vip"}, row.Promo.Groups)
					assert.Equal(t, &model.ModelPriceView{BaseInput: 5, BaseOutput: 10, EffectiveInput: 4, EffectiveOutput: 8}, row.Price)
				} else {
					assert.Nil(t, row.Promo)
					assert.Equal(t, &model.ModelPriceView{BaseInput: 5, BaseOutput: 10, EffectiveInput: 5, EffectiveOutput: 10}, row.Price)
				}
			}
		})
	}
	pricing := model.GetPricing()
	require.Len(t, pricing, 3)
	for _, row := range pricing {
		assert.Nil(t, row.Lifecycle)
		assert.Nil(t, row.Promo)
		assert.Nil(t, row.Price)
	}
	catalog, err := model.GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	assert.Nil(t, catalog[0].Lifecycle)
	assert.Nil(t, catalog[0].Promo)
	assert.Nil(t, catalog[0].Price)
}

func TestLifecycleAdminPermissions(t *testing.T) {
	admin, _ := setupAccessTokenAudit(t)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.DB.AutoMigrate(&model.Promotion{}, &model.Model{}, &model.Ability{}, &model.Channel{}, &model.Vendor{}))
	model.InvalidatePricingCache()
	t.Cleanup(model.InvalidatePricingCache)
	reader, _ := createScopedAccessToken(t, admin.Id, 0, "model:read")
	unrelated, _ := createScopedAccessToken(t, admin.Id, 0, "profile:read")
	const base = "/api/apiduo/admin/model-lifecycle"
	router := gin.New()
	group := router.Group(base, middleware.DisableCache(), middleware.AdminAuth())
	group.GET("/models", ListModelLifecycle)
	group.POST("/actions", ModelLifecycleAction)
	group.POST("/scan", RunModelLifecycleScan)
	group.GET("/promotions", ListPromotions)
	group.GET("/settings", GetLifecycleSettings)
	group.POST("/promotions", CreatePromotion)
	group.PUT("/promotions/:id", UpdatePromotion)
	group.DELETE("/promotions/:id", DeletePromotion)
	group.PUT("/settings", UpdateLifecycleSettings)
	for _, path := range []string{base + "/promotions", base + "/settings", base + "/models"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		assert.Equal(t, http.StatusForbidden, accessTokenRequest(router, http.MethodGet, path, unrelated, "", "").Code)
		allowed := accessTokenRequest(router, http.MethodGet, path, reader, "", "")
		assert.Equal(t, http.StatusOK, allowed.Code)
		var response struct{ Success bool }
		require.NoError(t, common.Unmarshal(allowed.Body.Bytes(), &response))
		assert.True(t, response.Success, allowed.Body.String())
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/actions"}, {http.MethodPost, "/scan"},
		{http.MethodPost, "/promotions"}, {http.MethodPut, "/promotions/1"},
		{http.MethodDelete, "/promotions/1"}, {http.MethodPut, "/settings"},
	} {
		rec := accessTokenRequest(router, tc.method, base+tc.path, reader, "", "{}")
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "model:write")
	}
}

func TestPromotionAdminCRUD(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Promotion{}))
	t.Cleanup(model.InvalidatePricingCache)
	const path = "/api/apiduo/admin/model-lifecycle/promotions"
	var failure struct {
		Success bool
		Message string
	}
	draft := gin.H{"name": " Sale ", "kind": "free", "factor": 0.8, "start_at": 1, "end_at": 20000000000, "enabled": true,
		"scope_models": []string{" x ", "x", "y"}, "groups": []string{"vip", " vip "}, "copy": " Deal ", "priority": -3, "total_budget": 50}
	modelManagementRequest(t, CreatePromotion, http.MethodPost, path, draft, &failure)
	require.False(t, failure.Success)
	assert.Equal(t, "free promotion requires the budget ledger and is disabled", failure.Message)
	draft["kind"] = "discount"
	var created struct {
		Success bool
		Data    model.Promotion
	}
	modelManagementRequest(t, CreatePromotion, http.MethodPost, path, draft, &created)
	require.True(t, created.Success)
	row := created.Data
	require.Positive(t, row.Id)
	assert.Equal(t, "Sale", row.Name)
	assert.Equal(t, "Deal", row.Copy)
	assert.Equal(t, "x,y", row.ScopeModels)
	assert.Equal(t, "vip", row.Groups)
	assert.Equal(t, -3, row.Priority)
	var listed struct {
		Success bool
		Data    struct {
			Promotions []model.Promotion
			Now        int64
		}
	}
	modelManagementRequest(t, ListPromotions, http.MethodGet, path, nil, &listed)
	require.True(t, listed.Success)
	assert.Positive(t, listed.Data.Now)
	assert.Equal(t, []model.Promotion{row}, listed.Data.Promotions)
	id := strconv.FormatInt(row.Id, 10)
	withID := func(handler gin.HandlerFunc) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Params = gin.Params{{Key: "id", Value: id}}
			handler(c)
		}
	}
	var updated struct {
		Success bool
		Data    model.Promotion
	}
	replacement := gin.H{"name": "Off", "kind": "discount", "factor": 1, "start_at": 1, "end_at": 2}
	modelManagementRequest(t, withID(UpdatePromotion), http.MethodPut, path+"/"+id, replacement, &updated)
	require.True(t, updated.Success)
	saved, err := model.GetPromotion(row.Id)
	require.NoError(t, err)
	assert.Equal(t, updated.Data, *saved)
	assert.Equal(t, row.CreatedTime, saved.CreatedTime)
	assert.False(t, saved.Enabled)
	assert.Empty(t, saved.Groups)
	assert.Empty(t, saved.ScopeModels)
	assert.Empty(t, saved.Copy)
	assert.Zero(t, saved.TotalBudget)
	assert.Zero(t, saved.Priority)
	var deleted struct{ Success bool }
	modelManagementRequest(t, withID(DeletePromotion), http.MethodDelete, path+"/"+id, nil, &deleted)
	require.True(t, deleted.Success)
	modelManagementRequest(t, withID(DeletePromotion), http.MethodDelete, path+"/"+id, nil, &failure)
	assert.False(t, failure.Success)
	assert.Contains(t, failure.Message, "not found")
	modelManagementRequest(t, withID(UpdatePromotion), http.MethodPut, path+"/"+id, replacement, &failure)
	assert.False(t, failure.Success)
	assert.Contains(t, failure.Message, "not found")
	id = "0"
	modelManagementRequest(t, withID(DeletePromotion), http.MethodDelete, path+"/0", nil, &failure)
	assert.Equal(t, "Invalid parameters", failure.Message)
	modelManagementRequest(t, CreatePromotion, http.MethodPost, path, gin.H{"groups": "vip"}, &failure)
	assert.Equal(t, "Invalid parameters", failure.Message)
}

func TestLifecycleAdminSettings(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	t.Cleanup(model.InvalidatePricingCache)
	const path = "/api/apiduo/admin/model-lifecycle/settings"
	opts := lifecycle.DefaultOptions()
	opts.NewDays, opts.AutoRetireMode = 5, lifecycle.ModeRecommend
	type result struct {
		Success bool
		Data    struct {
			Options       lifecycle.Options
			Defaults      lifecycle.Options
			IdleScanAt    int64 `json:"idle_scan_at"`
			TrackingReady bool  `json:"tracking_ready"`
		}
	}
	var put, get result
	scan := time.Now().Unix()
	require.NoError(t, model.SetOptionRaw(model.ModelLifecycleIdleScanAtOptionKey, strconv.FormatInt(scan, 10)))
	modelManagementRequest(t, UpdateLifecycleSettings, http.MethodPut, path, opts, &put)
	require.True(t, put.Success)
	assert.Equal(t, opts, put.Data.Options)
	assert.Equal(t, lifecycle.DefaultOptions(), put.Data.Defaults)
	assert.Equal(t, scan, put.Data.IdleScanAt)
	assert.True(t, put.Data.TrackingReady)
	modelManagementRequest(t, GetLifecycleSettings, http.MethodGet, path, nil, &get)
	assert.Equal(t, put, get)
}

func TestLifecycleAdminModelsAndScan(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.Log{}, &model.SubscriptionPlan{}, &model.UserSubscription{}))
	t.Cleanup(model.InvalidatePricingCache)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&[]model.Model{
		{ModelName: "pending", ReleaseDate: "2099-01-01"},
		{ModelName: "retired", SunsetDate: "2000-01-01"},
		{ModelName: "plan", LastUsedAt: 1},
		{ModelName: "used", LastUsedAt: 1},
	}).Error)
	require.NoError(t, db.Create(&model.SubscriptionPlan{Enabled: true, CodingEnabled: true, CodingModelPrefixes: `["plan"]`}).Error)
	require.NoError(t, db.Create(&model.Log{ModelName: "used@custom", Type: model.LogTypeConsume, CreatedAt: now - 1}).Error)
	const base = "/api/apiduo/admin/model-lifecycle"
	var scan struct {
		Success bool
		Data    model.ModelLifecycleScanResult
	}
	rec := modelManagementRequest(t, RunModelLifecycleScan, http.MethodPost, base+"/scan", nil, &scan)
	require.True(t, scan.Success, rec.Body.String())
	assert.EqualValues(t, 1, scan.Data.TotalCalls)
	assert.Equal(t, 1, scan.Data.UpdatedModels)
	var listed struct {
		Success bool
		Data    struct {
			Now  int64
			Scan struct {
				At     int64
				Ready  bool
				Status model.ModelLifecycleScanResult
			}
			Summary model.ModelLifecycleSummary
			Models  []model.AdminModelLifecycleRow
		}
	}
	rec = modelManagementRequest(t, ListModelLifecycle, http.MethodGet, base+"/models", nil, &listed)
	require.True(t, listed.Success, rec.Body.String())
	assert.GreaterOrEqual(t, listed.Data.Now, now)
	assert.True(t, listed.Data.Scan.Ready)
	assert.Equal(t, scan.Data.At, listed.Data.Scan.At)
	assert.Equal(t, scan.Data, listed.Data.Scan.Status)
	assert.Equal(t, model.ModelLifecycleSummary{Pending: 1, Retired: 1, Sale: 2, Hidden: 2, Protected: 1}, listed.Data.Summary)
	require.Len(t, listed.Data.Models, 4)
	assert.Equal(t, "pending", listed.Data.Models[0].Lifecycle.State)
	assert.True(t, listed.Data.Models[1].Protected)
	assert.Equal(t, "retired", listed.Data.Models[2].Lifecycle.State)
	assert.Equal(t, now-1, listed.Data.Models[3].LastUsedAt)
	var action struct {
		Success bool
		Data    model.Model
		Message string
	}
	rec = modelManagementRequest(t, ModelLifecycleAction, http.MethodPost, base+"/actions", gin.H{"action": "restore", "model_name": "retired", "pinned": true}, &action)
	require.True(t, action.Success, rec.Body.String())
	assert.Empty(t, action.Data.SunsetDate)
	assert.True(t, action.Data.AutoRetirePinned)
	assert.GreaterOrEqual(t, action.Data.LastUsedAt, now)
	for _, tc := range []struct {
		body    gin.H
		message string
	}{
		{gin.H{"action": "pin"}, "Invalid parameters"},
		{gin.H{"action": "pin", "model_name": "missing"}, "model not found"},
	} {
		modelManagementRequest(t, ModelLifecycleAction, http.MethodPost, base+"/actions", tc.body, &action)
		assert.False(t, action.Success)
		assert.Equal(t, tc.message, action.Message)
	}
}
