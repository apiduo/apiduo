package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserListPublicCodingPlans(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	engine.GET("/public-plans", UserListPublicCodingPlans)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })

	// 站点在售模型目录：只有命中前缀白名单的模型应解析进 coding_models。
	channel := &model.Channel{Name: "coding-src", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(channel).Error)
	for _, name := range []string{"claude-sonnet-4-5", "gpt-4o"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}

	visible := &model.SubscriptionPlan{
		Title:                    "Pro",
		Subtitle:                 "For daily coding",
		PriceAmount:              99,
		Currency:                 "USD",
		TotalAmount:              120,
		Enabled:                  true,
		SortOrder:                2,
		CodingEnabled:            true,
		CodingProtocols:          model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:      model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:      12,
		CodingWindowWeekQuota:    45,
		CodingWindowShortSeconds: 3600,
		CodingWindowLongSeconds:  86400,
		CodingConcurrencyLimit:   4,
		CodingTokenLimit:         4,
		CodingTeamSeats:          3,
		CodingSeatTokenLimit:     2, CodingSeatConcurrencyLimit: 1,
		CodingResetLimit:  2,
		FirstPurchaseOnly: true,
		DurationUnit:      model.SubscriptionDurationMonth,
		DurationValue:     1,
		CodingVersion:     "v1",
	}
	require.NoError(t, model.DB.Create(visible).Error)

	disabled := *visible
	disabled.Id = 0
	disabled.Title = "Disabled"
	disabled.Enabled = false
	require.NoError(t, model.DB.Create(&disabled).Error)
	// enabled 列带 default:true，GORM 会忽略 false 零值，创建后显式落盘。
	require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", disabled.Id).Update("enabled", false).Error)

	legacy := *visible
	legacy.Id = 0
	legacy.Title = "Legacy"
	legacy.CodingEnabled = false
	require.NoError(t, model.DB.Create(&legacy).Error)

	readPayload := func(recorder *httptest.ResponseRecorder) (bool, []map[string]any) {
		var envelope struct {
			Success bool `json:"success"`
			Data    struct {
				Enabled     bool             `json:"enabled"`
				DisplayName string           `json:"display_name"`
				Plans       []map[string]any `json:"plans"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope), recorder.Body.String())
		require.True(t, envelope.Success)
		return envelope.Data.Enabled, envelope.Data.Plans
	}

	recorder := codingPlanRequest(engine, http.MethodGet, "/public-plans", nil)
	assert.Equal(t, http.StatusOK, recorder.Code)
	enabled, plans := readPayload(recorder)
	require.True(t, enabled)
	require.Len(t, plans, 1)
	plan := plans[0]
	assert.Equal(t, "Pro", plan["title"])
	assert.Equal(t, "For daily coding", plan["subtitle"])
	assert.EqualValues(t, 99, plan["price_amount"])
	assert.EqualValues(t, 120, plan["total_amount"])
	assert.EqualValues(t, 12, plan["coding_window_5h_quota"])
	assert.EqualValues(t, 45, plan["coding_window_week_quota"])
	assert.EqualValues(t, 3600, plan["coding_window_short_seconds"])
	assert.EqualValues(t, 86400, plan["coding_window_long_seconds"])
	assert.EqualValues(t, 4, plan["coding_concurrency_limit"])
	assert.EqualValues(t, 4, plan["coding_token_limit"])
	assert.EqualValues(t, 3, plan["coding_team_seats"])
	assert.EqualValues(t, 2, plan["coding_seat_token_limit"])
	assert.EqualValues(t, 1, plan["coding_seat_concurrency_limit"])
	assert.EqualValues(t, 2, plan["coding_reset_limit"])
	assert.Equal(t, true, plan["first_purchase_only"], "落地页需要首开标记来突出首开优惠")
	assert.Equal(t, []any{"/v1/messages", "/v1/responses"}, plan["coding_protocols"])
	assert.Equal(t, []any{"claude-sonnet-*"}, plan["coding_model_prefixes"])
	assert.Equal(t, []any{"claude-sonnet-4-5"}, plan["coding_models"], "公开列表应把前缀解析为具体模型名")
	for _, hidden := range []string{"purchased_count", "max_purchase_per_user", "allow_balance_pay", "stripe_price_id", "creem_product_id", "waffo_pancake_product_id"} {
		_, exists := plan[hidden]
		assert.False(t, exists, "匿名公共列表不应暴露用户态/运营字段 %s", hidden)
	}

	// 支付合规未确认时不可售：返回空列表（开关仍为 true）。
	paymentSetting := operation_setting.GetPaymentSetting()
	paymentSetting.ComplianceConfirmed = false
	recorder = codingPlanRequest(engine, http.MethodGet, "/public-plans", nil)
	enabled, plans = readPayload(recorder)
	assert.True(t, enabled)
	assert.Empty(t, plans)

	// 全局开关关闭：enabled=false 且空列表。
	paymentSetting.ComplianceConfirmed = true
	require.NoError(t, model.SetCodingPlanEnabled(false))
	recorder = codingPlanRequest(engine, http.MethodGet, "/public-plans", nil)
	enabled, plans = readPayload(recorder)
	assert.False(t, enabled)
	assert.Empty(t, plans)
}

func TestGetStatusExposesSurfaceAndCodingPublicOrigin(t *testing.T) {
	previousMap := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() { common.OptionMap = previousMap })
	previousAddress := system_setting.ServerAddress
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	readStatus := func(host string) map[string]any {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "http://"+host+"/api/status", nil)
		ctx.Request.Host = host
		GetStatus(ctx)
		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
		require.True(t, payload.Success)
		return payload.Data
	}

	// 默认 full + 未配置 public origin 时，取 server_address。
	t.Setenv(common.ApiduoSurfaceEnv, "")
	t.Setenv(common.ApiduoCodingHostsEnv, "")
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "")
	system_setting.ServerAddress = "https://main.example.com/"
	status := readStatus("main.example.com")
	assert.Equal(t, "full", status["surface"])
	assert.Equal(t, "https://main.example.com", status["coding_public_origin"])

	// 显式 coding：状态按 Host 命中，public origin 取 env。
	t.Setenv(common.ApiduoCodingHostsEnv, "coding.example.com")
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "https://coding.example.com/")
	status = readStatus("coding.example.com")
	assert.Equal(t, "coding", status["surface"])
	assert.Equal(t, "https://coding.example.com", status["coding_public_origin"])
	status = readStatus("main.example.com")
	assert.Equal(t, "full", status["surface"])
	assert.Equal(t, "https://coding.example.com", status["coding_public_origin"])

	// 两者都缺时按请求 Host 推导。
	system_setting.ServerAddress = ""
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "")
	status = readStatus("127.0.0.1:39047")
	assert.Equal(t, "http://127.0.0.1:39047", status["coding_public_origin"])
}

func TestCodingPublicOriginForRequestPrefersEnvThenServerAddressThenHost(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	t.Setenv(common.ApiduoCodingPublicOriginEnv, "https://env.example.com/")
	system_setting.ServerAddress = "https://dash.example.com/"
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://host.example.com/", nil)
	assert.Equal(t, "https://env.example.com", CodingPublicOriginForRequest(ctx))

	t.Setenv(common.ApiduoCodingPublicOriginEnv, "")
	assert.Equal(t, "https://dash.example.com", CodingPublicOriginForRequest(ctx))

	system_setting.ServerAddress = ""
	assert.Equal(t, "http://host.example.com", CodingPublicOriginForRequest(ctx))
	assert.Equal(t, "", CodingPublicOriginForRequest(nil))
}

func TestGetStatusExposesCodingPlanEnabled(t *testing.T) {
	setupCodingPlanAdminAPI(t)
	previousMap := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() { common.OptionMap = previousMap })

	readStatus := func() map[string]any {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "http://main.example.com/api/status", nil)
		GetStatus(ctx)
		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
		require.True(t, payload.Success)
		return payload.Data
	}

	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })
	status := readStatus()
	assert.Equal(t, true, status["coding_plan_enabled"])
	assert.Equal(t, model.DefaultCodingPlanDisplayName, status["coding_plan_display_name"])
	assert.Equal(t, map[string]any{"mode": model.CodingPlanCurrencyInherit}, status["coding_plan_display_currency"])
	assert.Equal(t, map[string]any{"url_template": "", "prompt_template": ""}, status["coding_plan_workbuddy_link"], "未配置时下发空模板，由前端回落内置默认")

	savedLink, err := model.SetCodingPlanWorkBuddyLink(model.CodingPlanWorkBuddyLink{
		URLTemplate:    "workbuddy://task?prompt={prompt}",
		PromptTemplate: "网关：{base_url}\nKey：{key}",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = model.SetCodingPlanWorkBuddyLink(model.DefaultCodingPlanWorkBuddyLink())
	})
	status = readStatus()
	assert.Equal(t, map[string]any{"url_template": savedLink.URLTemplate, "prompt_template": savedLink.PromptTemplate}, status["coding_plan_workbuddy_link"])

	_, err = model.SetCodingPlanCurrencySetting(model.CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = model.SetCodingPlanCurrencySetting(model.DefaultCodingPlanCurrencySetting())
	})
	status = readStatus()
	assert.Equal(t, map[string]any{"mode": "CNY", "rate": 7.3}, status["coding_plan_display_currency"])

	require.NoError(t, model.SetCodingPlanEnabled(false))
	status = readStatus()
	assert.Equal(t, false, status["coding_plan_enabled"])
}

func TestGetStatusBrandingOverrideByHost(t *testing.T) {
	setupCodingPlanAdminAPI(t)
	previousMap := common.OptionMap
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() { common.OptionMap = previousMap })
	previousName, previousLogo := common.SystemName, common.Logo
	common.SystemName, common.Logo = "Main Site", "https://main.example.com/logo.png"
	t.Cleanup(func() {
		common.SystemName, common.Logo = previousName, previousLogo
		_, _ = model.SetCodingPlanSiteBranding(model.DefaultCodingPlanSiteBranding())
	})
	t.Setenv(common.ApiduoSurfaceEnv, common.SurfaceFull)
	t.Setenv(common.ApiduoCodingHostsEnv, "coding.example.com")
	t.Setenv(common.ApiduoCodingPublicOriginEnv, "https://coding.example.com")

	readStatus := func(host string) map[string]any {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "https://"+host+"/api/status", nil)
		ctx.Request.Host = host
		GetStatus(ctx)
		var payload struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload))
		require.True(t, payload.Success)
		return payload.Data
	}

	// No override: both hosts keep the global branding.
	assert.Equal(t, "Main Site", readStatus("coding.example.com")["system_name"])
	assert.Equal(t, "https://main.example.com/logo.png", readStatus("coding.example.com")["logo"])

	_, err := model.SetCodingPlanSiteBranding(model.CodingPlanSiteBranding{
		SiteName: "Code Site",
		Logo:     "https://cdn.example.com/code.png",
	})
	require.NoError(t, err)

	// Coding host gets the override; main and unknown hosts stay on the global branding.
	codingStatus := readStatus("coding.example.com")
	assert.Equal(t, "Code Site", codingStatus["system_name"])
	assert.Equal(t, "https://cdn.example.com/code.png", codingStatus["logo"])
	assert.Equal(t, "coding", codingStatus["surface"])
	mainStatus := readStatus("main.example.com")
	assert.Equal(t, "Main Site", mainStatus["system_name"])
	assert.Equal(t, "https://main.example.com/logo.png", mainStatus["logo"])
	assert.Equal(t, "full", mainStatus["surface"])
	unknownStatus := readStatus("evil.example.com")
	assert.Equal(t, "Main Site", unknownStatus["system_name"])
	assert.Equal(t, "https://main.example.com/logo.png", unknownStatus["logo"])

	// Partial override: only the configured field is replaced.
	_, err = model.SetCodingPlanSiteBranding(model.CodingPlanSiteBranding{SiteName: "Only Name"})
	require.NoError(t, err)
	partial := readStatus("coding.example.com")
	assert.Equal(t, "Only Name", partial["system_name"])
	assert.Equal(t, "https://main.example.com/logo.png", partial["logo"])
}
