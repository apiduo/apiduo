package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 设置保存先校验全部字段再原子写入：混合合法与非法字段的请求不能留下半套设置。
func TestAdminUpdateCodingPlanSettingsIsAtomic(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.False(t, model.IsCodingPlanEnabled())
	require.Equal(t, model.DefaultCodingPlanDisplayName, model.GetCodingPlanDisplayName())
	require.Equal(t, model.CodingPlanCurrencyInherit, model.GetCodingPlanCurrencySetting().Mode)

	cases := []gin.H{
		{
			"enabled":          true,
			"display_name":     "Half Applied",
			"display_currency": gin.H{"mode": "CUSTOM", "rate": 8}, // 缺 symbol
		},
		{
			"enabled":          true,
			"display_name":     "Half Applied",
			"site_branding":    gin.H{"logo": "javascript:alert(1)"},
			"display_currency": gin.H{"mode": "CNY", "rate": 7.3},
		},
		{
			"enabled":               true,
			"display_name":          "  ",
			"common_model_prefixes": []string{"claude-*"},
		},
	}
	for _, body := range cases {
		body["seat_budget_alerts_enabled"] = true
		body["ledger_audit_enabled"] = true
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", body))
		assert.False(t, envelope.Success, "混合非法字段的设置保存必须整体拒绝")
		assert.False(t, model.CodingPlanSeatBudgetAlertsEnabled())
		assert.False(t, model.CodingPlanLedgerAuditEnabled())
		assert.False(t, model.IsCodingPlanEnabled(), "拒绝的保存不得把开关置为开启")
		assert.Equal(t, model.DefaultCodingPlanDisplayName, model.GetCodingPlanDisplayName())
		assert.Equal(t, model.CodingPlanCurrencyInherit, model.GetCodingPlanCurrencySetting().Mode)
		assert.Empty(t, model.GetCodingPlanCommonModelPrefixes())
	}

	for _, key := range []string{"seat_budget_alerts_enabled", "ledger_audit_enabled"} {
		for _, enabled := range []bool{true, false} {
			update := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", gin.H{key: enabled}))
			list := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
			for _, env := range []codingPlanEnvelope{update, list} {
				require.True(t, env.Success, env.Message)
				var settings map[string]any
				require.NoError(t, common.Unmarshal(env.Data, &settings))
				assert.Equal(t, key == "seat_budget_alerts_enabled" && enabled, settings["seat_budget_alerts_enabled"])
				assert.Equal(t, key == "ledger_audit_enabled" && enabled, settings["ledger_audit_enabled"])
			}
		}
	}

	// 全部合法时一次性生效。
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", gin.H{
		"enabled":               true,
		"display_name":          "Plan Name",
		"display_currency":      gin.H{"mode": "CNY", "rate": 7.3},
		"common_model_prefixes": []string{"claude-*"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.True(t, model.IsCodingPlanEnabled())
	assert.Equal(t, "Plan Name", model.GetCodingPlanDisplayName())
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3}, model.GetCodingPlanCurrencySetting())
	assert.Equal(t, []string{"claude-*"}, model.GetCodingPlanCommonModelPrefixes())
}

// 旧上下架/编辑接口虽然不接收版本号，也必须刷新 coding_version，
// 使新配置页基于旧版本的保存触发冲突而不是静默覆盖。
func TestLegacyPlanEndpointsBumpCodingVersion(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	engine.PUT("/legacy-plans/:id/status", AdminUpdateSubscriptionPlanStatus)
	engine.PUT("/legacy-plans/:id", AdminUpdateSubscriptionPlan)

	plan := model.SubscriptionPlan{
		Title:                  "Versioned",
		PriceAmount:            9.9,
		Currency:               "USD",
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            1000,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-*"}),
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  200,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       2,
		CodingVersion:          "v-legacy-old",
	}
	require.NoError(t, model.DB.Create(&plan).Error)

	putStatus := func(enabled bool) codingPlanEnvelope {
		body, err := json.Marshal(gin.H{"enabled": enabled})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPut, "/legacy-plans/"+codingPlanID(plan.Id)+"/status", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return decodeCodingPlanEnvelope(t, rec)
	}
	env := putStatus(false)
	require.True(t, env.Success, env.Message)
	afterStatus := reloadCodingPlan(t, plan.Id)
	assert.False(t, afterStatus.Enabled)
	assert.NotEqual(t, "v-legacy-old", afterStatus.CodingVersion, "上下架必须刷新版本戳")
	assert.NotEmpty(t, afterStatus.CodingVersion)

	// 旧全量编辑接口同样刷新版本戳。
	updateBody := gin.H{
		"plan": gin.H{
			"title":          "Versioned Edited",
			"price_amount":   12.5,
			"duration_unit":  model.SubscriptionDurationMonth,
			"duration_value": 1,
			"total_amount":   1000,
			"enabled":        false,
		},
	}
	encoded, err := json.Marshal(updateBody)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, "/legacy-plans/"+codingPlanID(plan.Id), bytes.NewReader(encoded))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	env = decodeCodingPlanEnvelope(t, rec)
	require.True(t, env.Success, env.Message)
	afterEdit := reloadCodingPlan(t, plan.Id)
	assert.Equal(t, "Versioned Edited", afterEdit.Title)
	assert.NotEqual(t, afterStatus.CodingVersion, afterEdit.CodingVersion, "旧编辑接口必须刷新版本戳")
}

func TestCodingPlanTeamResetEndpoints(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	engine.POST("/general", AdminCreateSubscriptionPlan)
	engine.PUT("/general/:id", AdminUpdateSubscriptionPlan)
	plan := model.SubscriptionPlan{
		Title: "Team", PriceAmount: 99, TotalAmount: 120, CodingEnabled: true, CodingTeamSeats: 2,
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"claude-*"}),
		CodingWindow5hQuota: 12, CodingWindowWeekQuota: 45, CodingConcurrencyLimit: 4, CodingTokenLimit: 4,
		QuotaResetPeriod: model.SubscriptionResetNever, QuotaResetCustomSeconds: 3600,
	}
	created := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "POST", "/general", gin.H{"plan": plan}))
	require.True(t, created.Success, created.Message)
	require.NoError(t, common.Unmarshal(created.Data, &plan))
	require.Positive(t, plan.Id)
	for _, period := range []string{"daily", "weekly", "custom"} {
		plan.QuotaResetPeriod = period
		for _, route := range []struct{ method, path string }{{"POST", "/general"}, {"PUT", "/general/" + codingPlanID(plan.Id)}} {
			env := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, route.method, route.path, gin.H{"plan": plan}))
			require.False(t, env.Success)
			assert.Contains(t, env.Message, "Team plans cannot use automatic quota reset")
		}
	}
	assert.Equal(t, model.SubscriptionResetNever, reloadCodingPlan(t, plan.Id).QuotaResetPeriod)
	require.NoError(t, model.DB.Model(&plan).Updates(map[string]any{"coding_team_seats": 0, "quota_reset_period": "daily"}).Error)
	body := validCodingPlanBody()
	body["coding_team_seats"] = 2
	env := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "PUT", "/plans/"+codingPlanID(plan.Id), body))
	require.False(t, env.Success)
	assert.Contains(t, env.Message, "Team plans cannot use automatic quota reset")
	assert.Zero(t, reloadCodingPlan(t, plan.Id).CodingTeamSeats)
}
