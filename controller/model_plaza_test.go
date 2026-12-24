package controller

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModelPlazaDatabaseMatrix(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			t.Cleanup(model.InvalidatePricingCache)

			t.Run("catalog_local_date", func(t *testing.T) {
				var response struct {
					Success bool
					Today   string
				}
				before := time.Now().Format(time.DateOnly)
				modelManagementRequest(t, GetModelCatalog, http.MethodGet, "/api/models", nil, &response)
				require.True(t, response.Success)
				assert.Contains(t, []string{before, time.Now().Format(time.DateOnly)}, response.Today)
			})

			t.Run("unique_model_name", func(t *testing.T) {
				start := make(chan struct{})
				var wg sync.WaitGroup
				var results [2]error
				for i := range results {
					wg.Go(func() {
						row := model.Model{ModelName: "claimed", Status: 1}
						<-start
						results[i] = row.Insert()
					})
				}
				close(start)
				wg.Wait()
				if results[0] != nil {
					results[0], results[1] = results[1], results[0]
				}
				require.NoError(t, results[0])
				require.EqualError(t, results[1], "Model name already exists")
				other := model.Model{ModelName: "original", Description: "before", Status: 1}
				require.NoError(t, other.Insert())
				other.ModelName, other.Description = "claimed", "after"
				require.EqualError(t, other.Update(), "Model name already exists")
				var saved model.Model
				require.NoError(t, db.First(&saved, other.Id).Error)
				assert.Equal(t, "original", saved.ModelName)
				assert.Equal(t, "before", saved.Description)
				var count int64
				require.NoError(t, db.Model(&model.Model{}).Where("model_name = ?", "claimed").Count(&count).Error)
				assert.EqualValues(t, 1, count)
			})

			t.Run("scenes", func(t *testing.T) {
				previous := console_setting.GetConsoleSetting().PlazaScenes
				t.Cleanup(func() { console_setting.GetConsoleSetting().PlazaScenes = previous })
				main := model.Model{ModelName: "scene-main", Status: 1, Tags: "featured"}
				require.NoError(t, main.Insert())
				alias := model.Model{ModelName: "scene-alias", AliasOf: main.ModelName, Status: 1, Tags: "featured"}
				hidden := model.Model{ModelName: "scene-hidden", Status: 0, Tags: "featured"}
				require.NoError(t, alias.Insert())
				require.NoError(t, hidden.Insert())
				channel := model.Channel{Name: "plaza", Type: 1, Models: "scene-main,scene-alias,scene-hidden,scene-bare,@files/upload", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.UpdateAbilities(db))
				model.RefreshPricing()

				rule, ok := middleware.AccessTokenRouteRule("PUT /api/models/scenes")
				require.True(t, ok)
				assert.Equal(t, "model:write", rule.Scope())
				const path = "/api/models/scenes"
				var response struct {
					Success bool
					Data    struct {
						Raw    model.PlazaSceneSettingView
						Scenes []model.EffectivePlazaScene
					}
				}
				draft := console_setting.PlazaSceneSetting{
					Scenes: []console_setting.PlazaSceneConfig{{ID: "picks", Label: "Picks", Conditions: []console_setting.PlazaSceneCondition{{Field: "tags", Op: "has", Value: "featured"}}}},
					Order:  []string{"picks", "tool", "all"},
				}
				r := modelManagementRequest(t, ReplacePlazaScenes, http.MethodPut, path, draft, &response)
				require.True(t, response.Success, r.Body.String())
				stored := model.CurrentPlazaSceneSettingView()
				assert.Equal(t, stored, response.Data.Raw)
				assert.Equal(t, []string{"picks", "tool", "all"}, response.Data.Raw.Order[:3])
				require.Len(t, response.Data.Raw.Order, 12)
				require.Len(t, response.Data.Scenes, 12)
				require.Len(t, stored.Order, len(response.Data.Scenes))
				for i, scene := range response.Data.Scenes {
					assert.Equal(t, scene.ID, stored.Order[i])
				}
				assert.Equal(t, "picks", response.Data.Scenes[0].ID)
				assert.Equal(t, 1, response.Data.Scenes[0].Matched)
				assert.Equal(t, "all", response.Data.Scenes[2].ID)
				assert.Equal(t, 2, response.Data.Scenes[2].Matched)
				committed := common.OptionMap[model.PlazaScenesOptionKey]
				require.NotEmpty(t, committed)
				tooMany := make([]console_setting.PlazaSceneConfig, console_setting.MaxPlazaScenes+1)
				for i := range tooMany {
					tooMany[i] = draft.Scenes[0]
					tooMany[i].ID = fmt.Sprintf("scene-%d", i)
				}
				for _, invalid := range []any{
					gin.H{}, gin.H{"scenes": nil}, gin.H{"scenes": tooMany},
					gin.H{"scenes": draft.Scenes, "order": []string{"unknown"}},
					gin.H{"scenes": []gin.H{{"id": "bad", "label": "Bad", "conditions": []gin.H{{"field": "price", "op": "lte", "value": 1}}}}},
				} {
					modelManagementRequest(t, ReplacePlazaScenes, http.MethodPut, path, invalid, &response)
					require.False(t, response.Success)
				}
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("fail_plaza_update", func(tx *gorm.DB) {
					if tx.Statement.Table == "options" {
						tx.AddError(errors.New("injected scene write failure"))
					}
				}))
				empty := gin.H{"scenes": []any{}}
				modelManagementRequest(t, ReplacePlazaScenes, http.MethodPut, path, empty, &response)
				assert.False(t, response.Success)
				modelManagementRequest(t, BatchPatchPlazaScenes, http.MethodPost, path+"/batch", gin.H{"items": []gin.H{{"id": "audio", "patch": gin.H{"enabled": false}}}}, &response)
				assert.False(t, response.Success)
				require.NoError(t, db.Callback().Update().Remove("fail_plaza_update"))
				row := model.Option{Key: model.PlazaScenesOptionKey}
				require.NoError(t, db.First(&row).Error)
				assert.Equal(t, committed, row.Value)
				assert.Equal(t, committed, common.OptionMap[row.Key])
				assert.Equal(t, committed, console_setting.GetConsoleSetting().PlazaScenes)

				// A remote write has committed but has not reached this node's cache.
				draft.Scenes[0].Label = "Remote"
				raw, err := common.Marshal(draft)
				require.NoError(t, err)
				require.NoError(t, db.Model(&row).Update("value", string(raw)).Error)
				disabled := false
				changed, err := model.PatchPlazaScene("picks", model.PlazaScenePatch{Enabled: &disabled})
				require.NoError(t, err)
				assert.Equal(t, "Remote", changed.Label)
				assert.False(t, *changed.Enabled)
				order, err := model.SetPlazaSceneOrder([]string{"all"})
				require.NoError(t, err)
				require.Len(t, order, 12)
				assert.Equal(t, []string{"all", "picks", "tool", "code"}, order[:4])
				hiddenOnly, err := model.DeletePlazaScene("picks")
				require.NoError(t, err)
				assert.False(t, hiddenOnly)
				assert.NotContains(t, model.CurrentPlazaSceneSettingView().Order, "picks")
				_, err = model.CreatePlazaScene(draft.Scenes[0])
				require.NoError(t, err)
				assert.Contains(t, model.CurrentPlazaSceneSettingView().Order, "picks")
				modelManagementRequest(t, ReplacePlazaScenes, http.MethodPut, path, empty, &response)
				require.True(t, response.Success)
				assert.Empty(t, model.CurrentPlazaSceneSettingView().Scenes)
				assert.Empty(t, model.CurrentPlazaSceneSettingView().Order)
				assert.Len(t, response.Data.Scenes, 11)
			})

			t.Run("patch_latest", func(t *testing.T) {
				stale := model.Model{ModelName: "plaza-patch", Description: "before", Status: 1}
				require.NoError(t, stale.Insert())
				require.NoError(t, db.Model(&stale).Update("description", "concurrent edit").Error)
				require.NoError(t, stale.Patch(map[string]any{"license": "open"}))
				var saved model.Model
				require.NoError(t, db.First(&saved, stale.Id).Error)
				assert.Equal(t, "concurrent edit", saved.Description)
				assert.Equal(t, "open", saved.License)

				other := model.Model{ModelName: "plaza-other", Status: 1}
				require.NoError(t, other.Insert())
				var response struct {
					Success bool
					Data    struct {
						Updated []int
						Failed  []struct {
							ID    int
							Error string
						}
					}
				}
				body := modelBatchPatchRequest{IDs: []int{stale.Id, other.Id}, Patch: map[string]any{"alias_of": stale.ModelName}}
				modelManagementRequest(t, BatchPatchModelMeta, http.MethodPost, "/api/models/batch", body, &response)
				require.True(t, response.Success)
				assert.Equal(t, []int{other.Id}, response.Data.Updated)
				require.Len(t, response.Data.Failed, 1)
				assert.Equal(t, stale.Id, response.Data.Failed[0].ID)
				assert.Contains(t, response.Data.Failed[0].Error, "itself")
				require.NoError(t, db.First(&other, other.Id).Error)
				assert.Equal(t, stale.ModelName, other.AliasOf)
			})

			t.Run("patch_contract", func(t *testing.T) {
				row := model.Model{ModelName: "patch-endpoints", Status: 1, SyncOfficial: 1}
				require.NoError(t, row.Insert())
				patch := func(body gin.H) bool {
					var response struct{ Success bool }
					modelManagementRequest(t, func(c *gin.Context) {
						c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(row.Id)}}
						PatchModelMeta(c)
					}, http.MethodPatch, "/api/models/"+strconv.Itoa(row.Id), body, &response)
					return response.Success
				}
				require.True(t, patch(gin.H{"endpoints": gin.H{"openai": "/v1/chat/completions"}}))
				require.NoError(t, db.First(&row, row.Id).Error)
				assert.JSONEq(t, `{"openai":"/v1/chat/completions"}`, row.Endpoints)
				const encoded = `{"openai":{"path":"/v1/custom,a","method":"POST"},"test":"/v1/test"}`
				require.True(t, patch(gin.H{"endpoints": encoded}))
				for _, invalid := range []any{[]string{"openai"}, `["openai"]`, gin.H{"openai": "relative"}, gin.H{"openai": gin.H{"path": "/", "method": "INVALID"}}} {
					assert.False(t, patch(gin.H{"endpoints": invalid}))
				}
				assert.False(t, patch(gin.H{"sync_official": 2}))
				require.NoError(t, db.First(&row, row.Id).Error)
				assert.JSONEq(t, encoded, row.Endpoints)
				assert.Equal(t, 1, row.SyncOfficial)
			})

			t.Run("metadata_rules", func(t *testing.T) {
				for _, row := range []model.Model{
					{ModelName: "rules-", NameRule: model.NameRulePrefix, Status: 1},
					{ModelName: "rules-private-", NameRule: model.NameRulePrefix, Status: 0},
					{ModelName: "hidden-exact", Status: 0},
					{ModelName: "-suffix", NameRule: model.NameRuleSuffix, Status: 1},
					{ModelName: "middle", NameRule: model.NameRuleContains, Status: 1},
				} {
					require.NoError(t, row.Insert())
				}
				channel := model.Channel{Name: "rules", Type: 1, Models: "rules-private-child,hidden-exact,fresh-name", Group: "default", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.UpdateAbilities(db))
				result, err := model.BackfillModelMeta([]string{"rules-private-child", "hidden-exact", "another-suffix", "a-middle-b", "fresh-name"})
				require.NoError(t, err)
				assert.Equal(t, model.ModelBackfillResult{Created: 1, Skipped: 4}, *result)
				var fresh model.Model
				require.NoError(t, db.Where("model_name = ?", "fresh-name").First(&fresh).Error)
				rows := []*model.Model{{ModelName: "rules-private-child"}, {ModelName: "hidden-exact"}, &fresh}
				require.NoError(t, enrichModels(rows))
				assert.Equal(t, model.ModelSquareHidden, rows[0].SquareState)
				assert.Equal(t, model.ModelSquareHidden, rows[1].SquareState)
				assert.Equal(t, model.ModelSquareVisible, rows[2].SquareState)
				catalog, err := model.GetModelCatalog()
				require.NoError(t, err)
				var names []string
				for _, entry := range catalog {
					names = append(names, entry.ModelName)
				}
				assert.NotContains(t, names, "rules-private-child")
				assert.NotContains(t, names, "hidden-exact")
				assert.Contains(t, names, "fresh-name")
				for _, item := range model.GetPricing() {
					assert.NotEqual(t, "rules-private-child", item.ModelName)
				}
			})

			t.Run("price_missing", func(t *testing.T) {
				previous := operation_setting.SelfUseModeEnabled
				t.Cleanup(func() {
					operation_setting.SelfUseModeEnabled = previous
					model.InvalidatePricingCache()
				})
				channel := model.Channel{Name: "price-missing", Type: 1, Models: "no-ratio,zero-ratio,fixed-price", Group: "price-test", Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, channel.UpdateAbilities(db))
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"zero-ratio":0}`))
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"fixed-price":3}`))
				for _, selfUse := range []bool{false, true} {
					operation_setting.SelfUseModeEnabled = selfUse
					model.RefreshPricing()
					rows := filterPricingByUsableGroups(model.GetPricing(), map[string]string{"price-test": "test"})
					require.Len(t, rows, 3)
					for _, row := range rows {
						raw, err := common.Marshal(row)
						require.NoError(t, err)
						var fields map[string]any
						require.NoError(t, common.Unmarshal(raw, &fields))
						if row.ModelName == "no-ratio" {
							assert.Equal(t, 37.5, row.ModelRatio)
						}
						if row.ModelName == "no-ratio" && !selfUse {
							assert.Equal(t, true, fields["price_missing"])
						} else {
							assert.NotContains(t, fields, "price_missing", row.ModelName)
						}
					}
				}
			})

			t.Run("pricing_first_write", func(t *testing.T) {
				// Simulate another writer winning the missing option before our insert.
				injected := false
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("plaza_competing_price", func(tx *gorm.DB) {
					row, ok := tx.Statement.Dest.(*model.Option)
					if !ok || row.Key != "ModelRatio" || injected {
						return
					}
					injected = true
					writer := tx.Session(&gorm.Session{NewDB: true})
					if dialect.kind == "postgres" {
						writer = db
					}
					tx.AddError(writer.Create(&model.Option{Key: "ModelRatio", Value: `{"first-writer":7}`}).Error)
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Create().Remove("plaza_competing_price")) })
				err := model.UpdateModelPricing([]model.ModelPricingChange{{
					ModelName: "second-writer", ExpectedVersion: model.ModelPricingVersion(model.PricingValues{}),
					Pricing: model.PricingValues{"ModelRatio": float64(2)},
				}})
				require.NoError(t, err)
				require.True(t, injected)
				snapshot, err := model.GetModelPricingSnapshot([]string{"first-writer", "second-writer"})
				require.NoError(t, err)
				require.Len(t, snapshot.Entries, 2)
				assert.Equal(t, 7.0, snapshot.Entries[0].Configured["ModelRatio"])
				assert.Equal(t, 2.0, snapshot.Entries[1].Configured["ModelRatio"])
			})

			t.Run("delete_plugin_prices", func(t *testing.T) {
				row := model.Model{ModelName: "remove-plugin-price", Status: 1}
				require.NoError(t, row.Insert())
				keep := row.ModelName + "-keep"
				overrides, err := common.Marshal(map[string]string{
					"alpha::" + row.ModelName: "1", "beta::" + row.ModelName: "2", "alpha::" + keep: "3",
				})
				require.NoError(t, err)
				require.NoError(t, db.Save(&model.Option{Key: billing_setting.PluginBillingExprOption, Value: string(overrides)}).Error)
				_, err = model.DeleteModelMetadata([]int{row.Id}, false, true)
				require.NoError(t, err)
				snapshot, err := model.GetModelPricingSnapshot([]string{row.ModelName, keep})
				require.NoError(t, err)
				require.Len(t, snapshot.Entries, 2)
				assert.Empty(t, snapshot.Entries[0].Configured)
				assert.Equal(t, map[string]any{"alpha": "3"}, snapshot.Entries[1].Configured[billing_setting.PluginBillingExprOption])
				assert.Equal(t, map[string]string{"alpha::" + keep: "3"}, billing_setting.GetPluginBillingExprCopy())
			})
		})
	}
}

func TestModelPatchSchema(t *testing.T) {
	var response struct {
		Data struct {
			Fields []struct {
				Name, Type, Format string
				Minimum, Maximum   *float64
				Values             []any
				Example            map[string]string
			}
		}
	}
	modelManagementRequest(t, GetModelPatchSchema, http.MethodGet, "/api/models/schema", nil, &response)
	want := map[string][]string{
		"kind": model.AllowedModelKinds(), "license": model.AllowedModelLicenses(),
		"capabilities": model.AllowedModelCapabilities(), "input_modalities": model.AllowedModelModalities(),
		"output_modalities": model.AllowedModelModalities(),
	}
	types := map[string]string{}
	for _, field := range response.Data.Fields {
		types[field.Name] = field.Type
		if values, ok := want[field.Name]; ok {
			require.Len(t, field.Values, len(values))
			for i, value := range field.Values {
				assert.Equal(t, values[i], value)
			}
			delete(want, field.Name)
		}
		if field.Name == "sort_order" {
			assert.Equal(t, "integer", field.Format)
			require.NotNil(t, field.Minimum)
			assert.Zero(t, *field.Minimum)
			require.NotNil(t, field.Maximum)
			assert.Equal(t, 999999.0, *field.Maximum)
		}
		if field.Name == "new_promo_factor" {
			require.NotNil(t, field.Minimum)
			require.NotNil(t, field.Maximum)
			assert.Equal(t, 0.01, *field.Minimum)
			assert.Equal(t, 1.0, *field.Maximum)
		}
		if field.Name == "endpoints" {
			assert.Equal(t, "/v1/chat/completions", field.Example["openai"])
		}
	}
	assert.Empty(t, want)
	assert.Equal(t, "int", types["sort_order"])
	assert.Equal(t, "float", types["new_promo_factor"])
	assert.Equal(t, "csv", types["tags"])
	assert.Equal(t, "object", types["endpoints"])
}

func TestModelDeletionPermissions(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.UserAccessToken{}, &model.SystemTask{}))
	common.IsMasterNode = true
	require.NoError(t, authz.Init(db))
	admin := model.User{Username: "plaza-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "plazaadmin"}
	require.NoError(t, db.Create(&admin).Error)
	root := model.User{Username: "plaza-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "plazaroot"}
	require.NoError(t, db.Create(&root).Error)
	limited, _ := createScopedAccessToken(t, root.Id, 0, "model:write")
	channelScope := service.AccessTokenScopeOf(authz.ChannelWrite)
	deniedAdmin, _ := createScopedAccessToken(t, admin.Id, 0, "model:write", channelScope)
	_, browser := createAccessTokenTestSession(t, admin.Id, "plaza-delete")
	require.NoError(t, authz.SetUserPermissions(admin.Id, authz.PermissionsMap{authz.ResourceChannel: {authz.ActionWrite: false}}))
	router := gin.New()
	router.DELETE("/api/models/:id", middleware.AdminAuth(), DeleteModelMeta)
	router.POST("/api/models/delete", middleware.AdminAuth(), BatchDeleteModelMeta)
	for _, batch := range []bool{false, true} {
		row := model.Model{ModelName: fmt.Sprintf("plaza-permission-%t", batch), Status: 1}
		require.NoError(t, row.Insert())
		for _, tc := range []struct {
			token, flag string
		}{
			{limited, "remove_pricing"},
			{limited, "remove_from_channels"},
			{browser, "remove_from_channels"},
			{deniedAdmin, "remove_from_channels"},
			{limited, ""},
		} {
			method, path, body := http.MethodDelete, "/api/models/"+strconv.Itoa(row.Id), ""
			if batch {
				method, path = http.MethodPost, "/api/models/delete"
				payload := map[string]any{"model_ids": []int{row.Id}}
				if tc.flag != "" {
					payload[tc.flag] = true
				}
				raw, err := common.Marshal(payload)
				require.NoError(t, err)
				body = string(raw)
			} else if tc.flag != "" {
				path += "?" + tc.flag + "=true"
			}
			r := accessTokenRequest(router, method, path, tc.token, "", body)
			if tc.flag != "" {
				require.Equal(t, http.StatusForbidden, r.Code, r.Body.String())
				require.NoError(t, db.First(&model.Model{}, row.Id).Error)
				continue
			}
			require.Equal(t, http.StatusOK, r.Code, r.Body.String())
			require.ErrorIs(t, db.First(&model.Model{}, row.Id).Error, gorm.ErrRecordNotFound)
		}
	}
	row := model.Model{ModelName: "plaza-permission-both", Status: 1}
	require.NoError(t, row.Insert())
	channelWriter, _ := createScopedAccessToken(t, root.Id, 0, "model:write", channelScope)
	full, _ := createScopedAccessToken(t, root.Id, 0, "model:write", channelScope, "option:write")
	path := fmt.Sprintf("/api/models/%d?remove_from_channels=true&remove_pricing=true", row.Id)
	r := accessTokenRequest(router, http.MethodDelete, path, channelWriter, "", "")
	require.Equal(t, http.StatusForbidden, r.Code, r.Body.String())
	assert.Contains(t, r.Body.String(), "option:write")
	r = accessTokenRequest(router, http.MethodDelete, path, full, "", "")
	require.Equal(t, http.StatusOK, r.Code, r.Body.String())
	require.ErrorIs(t, db.First(&model.Model{}, row.Id).Error, gorm.ErrRecordNotFound)
}

func TestModelUsageVisibilityDatabaseMatrix(t *testing.T) {
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous)) })
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"public":"Public"}`))
	for i, dialect := range []struct{ kind, env string }{
		{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}, {"clickhouse", "TEST_CLICKHOUSE_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := os.Getenv(dialect.env)
			if dialect.env != "" && dsn == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			if dialect.kind == "clickhouse" {
				modelManagementDB(t, "sqlite", "")
				logDB, _ := newAuditTestDatabase(t, dialect.kind, dsn)
				require.NoError(t, logDB.Exec(releasedClickHouseLogSchema).Error)
				model.LOG_DB = logDB
				common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
			} else {
				db := modelManagementDB(t, dialect.kind, dsn)
				require.NoError(t, db.AutoMigrate(&model.Log{}))
			}
			t.Cleanup(model.InvalidatePricingCache)
			for _, channel := range []model.Channel{
				{Name: "public", Type: 1, Models: "main,alias,fallback", Group: "public", Status: common.ChannelStatusEnabled},
				{Name: "private", Type: 1, Models: "private-main,private-alias", Group: "restricted", Status: common.ChannelStatusEnabled},
			} {
				require.NoError(t, model.DB.Create(&channel).Error)
				require.NoError(t, channel.UpdateAbilities(model.DB))
			}
			require.NoError(t, model.DB.Create(&[]model.Model{
				{ModelName: "alias", AliasOf: "main", Status: 1},
				{ModelName: "private-alias", AliasOf: "main", Status: 1},
				{ModelName: "fallback", AliasOf: "private-main", Status: 1},
			}).Error)
			model.RefreshPricing()
			now := common.GetTimestamp()
			for _, log := range []model.Log{
				{ModelName: "main", Type: model.LogTypeConsume, PromptTokens: 3},
				{ModelName: "alias", Type: model.LogTypeConsume, CompletionTokens: 6},
				{ModelName: "fallback", Type: model.LogTypeConsume, PromptTokens: 8},
				{ModelName: "private-main", Type: model.LogTypeConsume, PromptTokens: 42},
				{ModelName: "private-alias", Type: model.LogTypeConsume, PromptTokens: 30},
				{ModelName: "main", Type: model.LogTypeError, PromptTokens: 100},
			} {
				log.CreatedAt = now
				require.NoError(t, model.LOG_DB.Select("model_name", "type", "created_at", "prompt_tokens", "completion_tokens").Create(&log).Error)
			}
			// The aggregate cache is process-wide. Give each test database its own window.
			days := 7 + i
			for _, tc := range []struct {
				group string
				total int64
				rows  []model.ModelUsageRow
			}{
				{"", 17, []model.ModelUsageRow{{ModelName: "main", Tokens: 9, Calls: 2}, {ModelName: "fallback", Tokens: 8, Calls: 1}}},
				{"restricted", 89, []model.ModelUsageRow{{ModelName: "private-main", Tokens: 50, Calls: 2}, {ModelName: "main", Tokens: 39, Calls: 3}}},
			} {
				var response struct {
					Success bool
					Data    struct {
						Days   int
						Total  int64 `json:"total_tokens"`
						Models []model.ModelUsageRow
					}
				}
				handler := func(c *gin.Context) {
					if tc.group != "" {
						common.SetContextKey(c, constant.ContextKeyUserGroup, tc.group)
					}
					GetModelUsage(c)
				}
				modelManagementRequest(t, handler, http.MethodGet, "/api/models-usage?days="+strconv.Itoa(days), nil, &response)
				require.True(t, response.Success)
				assert.Equal(t, days, response.Data.Days)
				assert.Equal(t, tc.total, response.Data.Total, tc.group)
				assert.Equal(t, tc.rows, response.Data.Models, tc.group)
			}
		})
	}
}
