package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupSubscriptionRetireAPI 挂载普通订阅退场相关的用户侧与管理端接口（SQLite）。
func setupSubscriptionRetireAPI(t *testing.T) *gin.Engine {
	return setupSubscriptionRetireAPIWithDialect(t, "sqlite", "")
}

// setupSubscriptionRetireAPIWithDialect 按指定方言建独立数据库并挂载退场相关接口。
func setupSubscriptionRetireAPIWithDialect(t *testing.T, kind, dsn string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db := modelManagementDB(t, kind, dsn)
	// 每个测试用独立 SQLite 库，计划 ID 会重复；清掉进程级计划缓存避免读到上一个测试的计划。
	model.PurgeSubscriptionPlanCache()
	t.Cleanup(func() { _ = model.PurgeSubscriptionPlanCache() })
	require.NoError(t, db.AutoMigrate(
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionOrder{},
		&model.ApiduoInviteCode{},
		&model.ApiduoInviteBinding{},
		&model.ApiduoInvitePurchaseClaim{},
		&model.ApiduoInviteReward{},
		&model.SubscriptionPreConsumeRecord{},
		&model.TopUp{},
		&model.Option{},
		&model.User{},
	))

	paymentSetting := operation_setting.GetPaymentSetting()
	previousConfirmed, previousVersion := paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion
	paymentSetting.ComplianceConfirmed = true
	paymentSetting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() {
		paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion = previousConfirmed, previousVersion
	})

	engine := gin.New()
	engine.GET("/subscription/plans", GetSubscriptionPlans)
	engine.POST("/subscription/balance/pay", asTestUser(SubscriptionRequestBalancePay))
	engine.POST("/subscription/epay/pay", asTestUser(SubscriptionRequestEpay))
	engine.POST("/subscription/stripe/pay", asTestUser(SubscriptionRequestStripePay))
	engine.POST("/subscription/creem/pay", asTestUser(SubscriptionRequestCreemPay))
	engine.POST("/subscription/waffo-pancake/pay", asTestUser(SubscriptionRequestWaffoPancakePay))
	engine.PUT("/subscription/self/preference", asTestUser(UpdateSubscriptionPreference))
	engine.POST("/subscription/admin/plans", AdminCreateSubscriptionPlan)
	engine.PUT("/subscription/admin/plans/:id", AdminUpdateSubscriptionPlan)
	engine.PATCH("/subscription/admin/plans/:id", AdminUpdateSubscriptionPlanStatus)
	engine.POST("/subscription/admin/bind", AdminBindSubscription)
	engine.POST("/subscription/admin/users/:id/subscriptions", AdminCreateUserSubscription)
	return engine
}

func retiredTestPlan(overrides map[string]any) *model.SubscriptionPlan {
	plan := &model.SubscriptionPlan{
		Title:               "Legacy",
		PriceAmount:         9.9,
		Currency:            "USD",
		DurationUnit:        model.SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         1000,
		Enabled:             true,
		AllowWalletOverflow: common.GetPointer(true),
	}
	if coding, ok := overrides["coding_enabled"].(bool); ok && coding {
		plan.CodingEnabled = true
		plan.CodingProtocols = model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"})
		plan.CodingModelPrefixes = model.EncodeCodingStringList([]string{"codex*", "claude-sonnet-*"})
		plan.CodingWindow5hQuota = 12
		plan.CodingWindowWeekQuota = 45
		plan.CodingConcurrencyLimit = 4
		plan.CodingTokenLimit = 4
		plan.CodingVersion = "v1"
	}
	if enabled, ok := overrides["enabled"].(bool); ok {
		plan.Enabled = enabled
	}
	if total, ok := overrides["total_amount"].(int64); ok {
		plan.TotalAmount = total
	}
	if upgradeGroup, ok := overrides["upgrade_group"].(string); ok {
		plan.UpgradeGroup = upgradeGroup
	}
	return plan
}

func TestGetSubscriptionPlansOnlyReturnsEnabledCodingPlans(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)

	coding := retiredTestPlan(map[string]any{"coding_enabled": true})
	coding.Title = "Pro"
	require.NoError(t, model.DB.Create(coding).Error)

	disabledCoding := retiredTestPlan(map[string]any{"coding_enabled": true})
	disabledCoding.Title = "Retired"
	require.NoError(t, model.DB.Create(disabledCoding).Error)
	require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", disabledCoding.Id).Update("enabled", false).Error)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/subscription/plans", nil))
	require.True(t, envelope.Success, envelope.Message)

	var payload struct {
		Plans []SubscriptionPlanDTO `json:"plans"`
	}
	// GetSubscriptionPlans 直接返回数组而不是对象；兼容两种解析。
	if err := jsonUnmarshalFirst(envelope.Data, &payload.Plans); err != nil {
		require.NoError(t, err)
	}
	require.Len(t, payload.Plans, 1, "只应返回已启用的 Coding 计划")
	assert.Equal(t, coding.Id, payload.Plans[0].Plan.Id)
}

func TestBalancePayRejectsLegacyPlan(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", 1001, map[string]any{"plan_id": ordinary.Id})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Only Coding Plan plans can be purchased")
}

func TestEpayPayRejectsLegacyPlan(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/subscription/epay/pay", 1001, map[string]any{
		"plan_id":        ordinary.Id,
		"payment_method": "alipay",
	})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Only Coding Plan plans can be purchased")
}

func TestAdminCreateSubscriptionPlanRequiresCodingPlan(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	payloadFor := func(overrides map[string]any) map[string]any {
		plan := map[string]any{
			"title":                    "Pro",
			"price_amount":             99,
			"currency":                 "USD",
			"duration_unit":            "month",
			"duration_value":           1,
			"enabled":                  true,
			"total_amount":             120,
			"coding_enabled":           true,
			"coding_protocols":         model.EncodeCodingStringList([]string{"/v1/messages"}),
			"coding_model_prefixes":    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
			"coding_window_5h_quota":   12,
			"coding_window_week_quota": 45,
			"coding_concurrency_limit": 4,
			"coding_token_limit":       4,
			"upgrade_group":            "",
		}
		for key, value := range overrides {
			plan[key] = value
		}
		return map[string]any{"plan": plan}
	}

	t.Run("enabled legacy plan is rejected", func(t *testing.T) {
		body := payloadFor(map[string]any{"coding_enabled": false, "upgrade_group": ""})
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/plans", body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Only Coding Plan plans can be enabled")
	})

	t.Run("disabled draft is allowed", func(t *testing.T) {
		body := payloadFor(map[string]any{"enabled": false, "coding_enabled": false, "upgrade_group": ""})
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/plans", body))
		assert.True(t, envelope.Success, envelope.Message)
	})

	t.Run("coding plan zero price is rejected", func(t *testing.T) {
		body := payloadFor(map[string]any{"price_amount": 0})
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/plans", body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan price must be greater than 0")
	})

	t.Run("week window above monthly quota is rejected", func(t *testing.T) {
		body := payloadFor(map[string]any{"coding_window_week_quota": 121})
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/plans", body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan long window cannot exceed the monthly quota")
	})

	t.Run("valid coding plan forces wallet overflow off and clears groups", func(t *testing.T) {
		body := payloadFor(map[string]any{"upgrade_group": ""})
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/plans", body))
		require.True(t, envelope.Success, envelope.Message)
		var saved model.SubscriptionPlan
		require.NoError(t, jsonUnmarshalFirst(envelope.Data, &saved))
		require.NotNil(t, saved.AllowWalletOverflow)
		assert.False(t, *saved.AllowWalletOverflow)
		assert.Equal(t, "", saved.UpgradeGroup)
		assert.Equal(t, "", saved.DowngradeGroup)
		assert.True(t, len(saved.CodingVersion) > 1 && saved.CodingVersion[0] == 'v')
	})
}

func TestAdminUpdateSubscriptionPlanRejectsLegacyPlan(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)

	body := map[string]any{"plan": map[string]any{
		"title":          "Legacy edited",
		"price_amount":   9.9,
		"duration_unit":  "month",
		"duration_value": 1,
		"enabled":        true,
		"total_amount":   1000,
	}}
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/subscription/admin/plans/"+codingPlanID(ordinary.Id), body))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Legacy subscription plans are read-only")
}

func TestAdminUpdateSubscriptionPlanClearsCodingGroupFields(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	coding := retiredTestPlan(map[string]any{"coding_enabled": true, "upgrade_group": "pro"})
	allowOverflow := true
	coding.AllowWalletOverflow = &allowOverflow
	require.NoError(t, model.DB.Create(coding).Error)
	require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", coding.Id).Update("downgrade_group", "default").Error)

	body := map[string]any{"plan": map[string]any{
		"title":           "Pro edited",
		"price_amount":    99,
		"duration_unit":   "month",
		"duration_value":  1,
		"enabled":         true,
		"total_amount":    120,
		"upgrade_group":   "",
		"downgrade_group": "",
	}}
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/subscription/admin/plans/"+codingPlanID(coding.Id), body))
	require.True(t, envelope.Success, envelope.Message)

	var reloaded model.SubscriptionPlan
	require.NoError(t, model.DB.Where("id = ?", coding.Id).First(&reloaded).Error)
	assert.Equal(t, "", reloaded.UpgradeGroup)
	assert.Equal(t, "", reloaded.DowngradeGroup)
	require.NotNil(t, reloaded.AllowWalletOverflow)
	assert.False(t, *reloaded.AllowWalletOverflow)
	assert.Equal(t, "Pro edited", reloaded.Title)
}

func TestAdminUpdateSubscriptionPlanStatusOnlyAllowsDisablingLegacyPlan(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)
	path := "/subscription/admin/plans/" + codingPlanID(ordinary.Id)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPatch, path, map[string]any{"enabled": true}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Only Coding Plan plans can be enabled")

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPatch, path, map[string]any{"enabled": false}))
	assert.True(t, envelope.Success, envelope.Message)
}

func TestUpdateSubscriptionPreferenceForcesWalletOnly(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	user := &model.User{
		Username:    "retire-pref-user",
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(user).Error)

	encoded, err := json.Marshal(map[string]any{"billing_preference": "subscription_first"})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	testCtx, _ := gin.CreateTestContext(recorder)
	testCtx.Request = httptest.NewRequest(http.MethodPut, "/subscription/self/preference", bytes.NewReader(encoded))
	testCtx.Request.Header.Set("Content-Type", "application/json")
	testCtx.Set("id", user.Id)
	UpdateSubscriptionPreference(testCtx)
	_ = engine
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)

	var payload struct {
		BillingPreference string `json:"billing_preference"`
	}
	require.NoError(t, jsonUnmarshalFirst(envelope.Data, &payload))
	assert.Equal(t, "wallet_only", payload.BillingPreference)

	setting, err := model.GetUserSetting(user.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "wallet_only", setting.BillingPreference)
}

func TestAdminUpdateCodingPlanRetirePatches(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	plan := &model.SubscriptionPlan{
		Title:         "Pro",
		PriceAmount:   99,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   120,
		UpgradeGroup:  "pro",
	}
	require.NoError(t, model.DB.Create(plan).Error)
	path := "/plans/" + codingPlanID(plan.Id)

	t.Run("zero price when enabled is rejected", func(t *testing.T) {
		body := validCodingPlanBody()
		body["price_amount"] = 0
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan price must be greater than 0")
	})

	t.Run("weekly window above monthly quota is rejected", func(t *testing.T) {
		body := validCodingPlanBody()
		body["coding_window_week_quota"] = 121
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan long window cannot exceed the monthly quota")
	})

	t.Run("save makes version unique, clears group and wallet overflow", func(t *testing.T) {
		first := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, validCodingPlanBody()))
		require.True(t, first.Success, first.Message)
		var firstView CodingPlanAdminView
		require.NoError(t, jsonUnmarshalFirst(first.Data, &firstView))

		second := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, validCodingPlanBody()))
		require.True(t, second.Success, second.Message)
		var secondView CodingPlanAdminView
		require.NoError(t, jsonUnmarshalFirst(second.Data, &secondView))
		assert.NotEqual(t, firstView.CodingVersion, secondView.CodingVersion, "连续保存的版本戳不能相同")

		reloaded := reloadCodingPlan(t, plan.Id)
		assert.True(t, reloaded.CodingEnabled)
		assert.Equal(t, "", reloaded.UpgradeGroup)
		require.NotNil(t, reloaded.AllowWalletOverflow)
		assert.False(t, *reloaded.AllowWalletOverflow)
	})

	t.Run("disable restores allow wallet overflow", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, map[string]any{
			"title":          "Pro",
			"price_amount":   99,
			"total_amount":   120,
			"coding_enabled": false,
			// coding_enabled=false：关闭态不校验编码字段
		}))
		require.True(t, envelope.Success, envelope.Message)
		reloaded := reloadCodingPlan(t, plan.Id)
		assert.False(t, reloaded.CodingEnabled)
		require.NotNil(t, reloaded.AllowWalletOverflow)
		assert.True(t, *reloaded.AllowWalletOverflow)
	})
}

// jsonUnmarshalFirst 是 json.Unmarshal 的小包装，避免各测试重复 import encoding/json。
func jsonUnmarshalFirst(raw []byte, target any) error {
	return json.Unmarshal(raw, target)
}

// 全局开关关闭时：公开计划列表为空，五个购买入口一律拒绝新购（在途订单回调另行允许）。
func TestCodingPlanSwitchOffBlocksPlanListAndAllPurchaseEntries(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(false))

	coding := retiredTestPlan(map[string]any{"coding_enabled": true})
	coding.Title = "Pro"
	require.NoError(t, model.DB.Create(coding).Error)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/subscription/plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var plans []SubscriptionPlanDTO
	require.NoError(t, jsonUnmarshalFirst(envelope.Data, &plans))
	assert.Empty(t, plans, "开关关闭时公开计划列表必须为空")

	entries := []struct {
		name string
		path string
		body map[string]any
	}{
		{name: "balance", path: "/subscription/balance/pay", body: map[string]any{"plan_id": coding.Id}},
		{name: "epay", path: "/subscription/epay/pay", body: map[string]any{"plan_id": coding.Id, "payment_method": "alipay"}},
		{name: "stripe", path: "/subscription/stripe/pay", body: map[string]any{"plan_id": coding.Id}},
		{name: "creem", path: "/subscription/creem/pay", body: map[string]any{"plan_id": coding.Id}},
		{name: "waffo-pancake", path: "/subscription/waffo-pancake/pay", body: map[string]any{"plan_id": coding.Id}},
	}
	for _, entry := range entries {
		t.Run(entry.name, func(t *testing.T) {
			recorder := codingPlanUserRequest(engine, http.MethodPost, entry.path, 1001, entry.body)
			subEnvelope := decodeCodingPlanEnvelope(t, recorder)
			assert.False(t, subEnvelope.Success)
			assert.Contains(t, subEnvelope.Message, "Coding Plan is not on sale right now.")
		})
	}

	var orderCount int64
	require.NoError(t, model.DB.Model(&model.SubscriptionOrder{}).Count(&orderCount).Error)
	assert.Zero(t, orderCount, "开关关闭时不得创建任何新订单")
}

// 历史普通计划（CodingEnabled=false）在开关打开时仍被拒绝购买。
func TestCodingPlanSwitchOnStillRejectsLegacyPlanAcrossProviders(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	ordinary := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(ordinary).Error)

	for _, path := range []string{
		"/subscription/stripe/pay",
		"/subscription/creem/pay",
		"/subscription/waffo-pancake/pay",
	} {
		recorder := codingPlanUserRequest(engine, http.MethodPost, path, 1001, map[string]any{"plan_id": ordinary.Id})
		envelope := decodeCodingPlanEnvelope(t, recorder)
		assert.False(t, envelope.Success, path)
		assert.Contains(t, envelope.Message, "Only Coding Plan plans can be purchased", path)
	}
}

// 启用计划前必须通过与创建/编辑共用的完整 Coding 校验，不能只检查 coding_enabled。
func TestAdminUpdateSubscriptionPlanStatusValidatesCodingConfigBeforeEnabling(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	incomplete := retiredTestPlan(map[string]any{"coding_enabled": true, "enabled": false})
	// 清掉配置：只有 CodingEnabled 标志位，没有前缀/窗口/并发。
	// 协议白名单已由网关路径决定（2026-12-18），校验固定要求模型前缀等配置。
	incomplete.CodingProtocols = ""
	incomplete.CodingModelPrefixes = ""
	incomplete.CodingWindow5hQuota = 0
	incomplete.CodingWindowWeekQuota = 0
	incomplete.CodingConcurrencyLimit = 0
	incomplete.CodingTokenLimit = 0
	require.NoError(t, model.DB.Create(incomplete).Error)
	require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", incomplete.Id).Update("enabled", false).Error)

	path := "/subscription/admin/plans/" + codingPlanID(incomplete.Id)
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPatch, path, map[string]any{"enabled": true}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "at least one model prefix is required")

	// 停用不受校验限制，仍然允许。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPatch, path, map[string]any{"enabled": false}))
	assert.True(t, envelope.Success, envelope.Message)
}

// 编辑 Coding 计划同样走完整校验：不能把价格/月额度改成 0 或让周窗口超过月额度。
func TestAdminUpdateSubscriptionPlanRejectsInvalidCodingPlanEdits(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	coding := retiredTestPlan(map[string]any{"coding_enabled": true})
	coding.Title = "Pro"
	require.NoError(t, model.DB.Create(coding).Error)
	path := "/subscription/admin/plans/" + codingPlanID(coding.Id)

	body := func(overrides map[string]any) map[string]any {
		plan := map[string]any{
			"title":           "Pro",
			"price_amount":    99,
			"duration_unit":   "month",
			"duration_value":  1,
			"enabled":         true,
			"total_amount":    120,
			"upgrade_group":   "",
			"downgrade_group": "",
		}
		for k, v := range overrides {
			plan[k] = v
		}
		return map[string]any{"plan": plan}
	}

	t.Run("zero price rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body(map[string]any{"price_amount": 0})))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan price must be greater than 0")
	})

	t.Run("zero monthly quota rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body(map[string]any{"total_amount": 0})))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan requires a monthly quota greater than 0")
	})

	t.Run("week window above monthly quota rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body(map[string]any{"total_amount": 10})))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Coding Plan long window cannot exceed the monthly quota")
	})
}

func TestAdminBindSubscriptionRejectsLegacyAndInvalidCodingPlans(t *testing.T) {
	engine := setupSubscriptionRetireAPI(t)

	legacy := retiredTestPlan(nil)
	require.NoError(t, model.DB.Create(legacy).Error)

	coding := retiredTestPlan(map[string]any{"coding_enabled": true})
	coding.Title = "Pro Coding"
	require.NoError(t, model.DB.Create(coding).Error)

	broken := retiredTestPlan(map[string]any{"coding_enabled": true})
	broken.Title = "Broken Coding"
	broken.CodingWindow5hQuota = 100
	broken.CodingWindowWeekQuota = 45
	require.NoError(t, model.DB.Create(broken).Error)

	user := &model.User{
		Username:    "bind-target",
		Password:    "placeholder",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     "bind-target",
		AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(user).Error)

	t.Run("legacy plan bind is rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/bind", map[string]any{
			"user_id": user.Id,
			"plan_id": legacy.Id,
		}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Legacy subscription plans cannot be bound to users")
	})

	t.Run("legacy plan create user subscription is rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/users/"+codingPlanID(user.Id)+"/subscriptions", map[string]any{
			"plan_id": legacy.Id,
		}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Legacy subscription plans cannot be bound to users")
	})

	t.Run("coding plan with invalid window config is rejected", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/bind", map[string]any{
			"user_id": user.Id,
			"plan_id": broken.Id,
		}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "short window quota cannot exceed long window quota")
	})

	countSubs := func() int64 {
		var count int64
		require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
		return count
	}
	assert.Zero(t, countSubs(), "被拒绝的绑定不得创建订阅")

	t.Run("valid coding plan bind succeeds", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscription/admin/bind", map[string]any{
			"user_id": user.Id,
			"plan_id": coding.Id,
		}))
		require.True(t, envelope.Success, envelope.Message)
		assert.EqualValues(t, 1, countSubs())

		var bound model.UserSubscription
		require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", user.Id, coding.Id).First(&bound).Error)
		assert.True(t, bound.CodingEnabled)
		assert.Equal(t, coding.CodingProtocols, bound.CodingProtocols)
		assert.EqualValues(t, coding.CodingConcurrencyLimit, bound.CodingConcurrencyLimit)
	})
}
